#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Requeues the pull request of a merge group for which GitHub started no workflow, or
reruns its relay when it failed.

    python3 requeue_stalled.py

GitHub can drop the event of a new merge group: other apps add their check suites, but
no workflow starts, and the queue waits for its full check timeout. The script finds the
first entry of the main merge queue that waits for checks, has a check suite older than
STALL, and has no GitHub Actions check suite. It removes the pull request from the queue
and adds it again, which builds a new merge group with a new event. A dispatched CI run
is no substitute: it runs the jobs of a dispatch, and CodeQL skips its gate. The pull
request jumps to the front only when it was first, so no group ahead of it is built
again. When the queue refuses the add, the script adds it at the back through the
asynchronous merge API. It skips a stacked pull request, one whose base is not main.
The API removes the lowest layer of a stack, but the pull requests stacked on it leave
the queue with it, and it can refuse a higher layer.

It also looks at each entry that waits for checks and has no Review gate status. A
network fault can fail its Relay - Merge group run, or the Check - Review queue run
that the relay started, and then no gate posts. It reruns the failed run, or the relay
when no gate run started, up to attempt MAX_ATTEMPTS. A rerun is safe: a second gate
run posts the same status. When the last attempt fails, it prints a line that a person
must act on, and marks the group commit with the ALERT status, so no later sweep prints
it again. ALERT is not a required check.

It prints one line when it requeues a pull request, and the reruns to stderr. It
retries a failed add; when the pull request may be out of the queue, it prints a line
that names it and exits with status 1. Any other failed request also exits with status
1. The token must be an App token: a queue add by GITHUB_TOKEN starts no workflow.
Environment: GH_TOKEN, RERUN_TOKEN (a token that can rerun jobs and post commit
statuses), and GITHUB_REPOSITORY.
"""

import json
import os
import subprocess
import sys
import time
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

# Of 999 merge groups from 2026-11-18 to 2026-12-02, the slowest got its first Actions
# check suite 12 minutes after its first check suite. The queue waits 120 minutes.
STALL = timedelta(minutes=20)
ADD_ATTEMPTS = 3
ADD_DELAY = 10
MAX_ATTEMPTS = 3
FAILED = ("failure", "timed_out")
# A dispatch starts its run within seconds.
LINK_WAIT = timedelta(minutes=5)
ALERT = "Relay alert"
# 15368 is the id of the GitHub Actions app. The query reads no app of a check suite:
# the app of an organization with an IP allow list fails the whole query.
QUERY = """query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    mergeQueue(branch: "main") {
      entries(first: 100) {
        nodes {
          position
          state
          pullRequest { id number headRefOid baseRefName }
          headCommit {
            oid
            checkSuites(first: 50) { nodes { createdAt } }
            status { context(name: "Review gate") { state } }
            alert: status { context(name: "Relay alert") { state } }
            actions: checkSuites(filterBy: {appId: 15368}) { totalCount }
          }
        }
      }
    }
  }
}"""
QUEUED = """query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) { mergeQueueEntry { position } }
  }
}"""
DEQUEUE = """mutation($id: ID!) {
  dequeuePullRequest(input: {id: $id}) { clientMutationId }
}"""
ENQUEUE = """mutation($id: ID!, $jump: Boolean!) {
  enqueuePullRequest(input: {pullRequestId: $id, jump: $jump}) { clientMutationId }
}"""

# Calls `gh api` with its arguments and returns the output.
Api = Callable[..., str]
Entry = dict[str, Any]
Run = dict[str, Any]
Line = tuple[str, bool]


class Unmarked(Exception):
    """The sweep printed the alert of a group but could not mark its commit."""

    def __init__(self, lines: list[Line], numbers: list[int]) -> None:
        super().__init__(numbers)
        self.lines = lines
        self.numbers = numbers


def stalled(entries: list[Entry], now: datetime) -> Entry | None:
    """Returns the entry with the lowest position whose merge group waits for checks,
    has a check suite created before now - STALL, and has no GitHub Actions check
    suite. It skips a stacked pull request. A merge group with no check suite yet has
    no known age, so it never stalls."""
    for entry in sorted(entries, key=lambda e: e["position"]):
        commit = entry["headCommit"]
        if entry["state"] != "AWAITING_CHECKS" or commit is None:
            continue
        if entry["pullRequest"]["baseRefName"] != "main":
            continue
        suites = commit["checkSuites"]["nodes"]
        if not suites or commit["actions"]["totalCount"]:
            continue
        created = min(datetime.fromisoformat(s["createdAt"]) for s in suites)
        if created <= now - STALL:
            return entry
    return None


def ungated(entries: list[Entry]) -> list[Entry]:
    """Returns the entries, lowest position first, whose merge group waits for checks
    and has no Review gate status."""
    return [
        e
        for e in sorted(entries, key=lambda e: e["position"])
        if e["state"] == "AWAITING_CHECKS"
        and e["headCommit"] is not None
        and ((e["headCommit"].get("status") or {}).get("context")) is None
    ]


def _run(read: Api, path: str, jq: str) -> Run | None:
    out = read(path, "--jq", jq)
    run: Run | None = json.loads(out) if out.strip() not in ("", "null") else None
    return run


def _relay_run(read: Api, repo: str, sha: str) -> Run | None:
    return _run(
        read,
        f"repos/{repo}/actions/workflows/relay.merge-group.yaml/runs?head_sha={sha}"
        "&event=merge_group&per_page=1",
        ".workflow_runs[0]",
    )


def _gate_run(read: Api, repo: str, sha: str, since: str) -> Run | None:
    """Returns the newest Check - Review queue run for sha created at or after since.
    The run is dispatched on the default branch, so only its name holds sha."""
    return _run(
        read,
        f"repos/{repo}/actions/workflows/check.review.queue.yaml/runs"
        f"?event=workflow_dispatch&created=%3E%3D{since}&per_page=100",
        f'[.workflow_runs[] | select(.display_title == "Review gate {sha}")][0]',
    )


def _alerted(entry: Entry) -> bool:
    return ((entry["headCommit"].get("alert") or {}).get("context")) is not None


def _ago(run: Run, now: datetime) -> timedelta:
    return now - datetime.fromisoformat(run["updated_at"])


def _target(read: Api, repo: str, sha: str, now: datetime) -> tuple[Run, str] | None:
    """Returns the completed run to rerun so that the Review gate of sha runs, and
    what it is, or None when no run needs one."""
    relay = _relay_run(read, repo, sha)
    if relay is None or relay["status"] != "completed":
        return None
    if relay["conclusion"] in FAILED:
        return relay, "relay"
    if relay["conclusion"] != "success":
        return None
    gate = _gate_run(read, repo, sha, relay["created_at"])
    if gate is None:
        # The dispatch can land without a run, and a run can appear a little late.
        return (relay, "relay") if _ago(relay, now) >= LINK_WAIT else None
    if gate["status"] == "completed" and gate["conclusion"] in FAILED:
        return gate, "Review gate run"
    return None


def rerun_gates(
    read: Api, rerun: Api, repo: str, entries: list[Entry], now: datetime
) -> list[Line]:
    """For each entry in ungated, reruns the failed relay or Check - Review queue run
    of its group, or the relay whose dispatch started no run, below attempt
    MAX_ATTEMPTS. At MAX_ATTEMPTS, alerts once for each group commit: when the commit
    has no ALERT status, it adds a line that a person must act on and posts the
    status. Returns a line for each, and whether a person must act on it. Raises
    Unmarked, with the lines, when a status post failed."""
    lines: list[Line] = []
    unmarked = []
    for entry in ungated(entries):
        sha = entry["headCommit"]["oid"]
        found = _target(read, repo, sha, now)
        if found is None:
            continue
        run, what = found
        number = entry["pullRequest"]["number"]
        if run["run_attempt"] < MAX_ATTEMPTS:
            how = "rerun-failed-jobs" if run["conclusion"] in FAILED else "rerun"
            rerun(f"repos/{repo}/actions/runs/{run['id']}/{how}", "-X", "POST")
            lines.append((f"Reran the {what} of #{number}. {run['html_url']}", False))
            continue
        if _alerted(entry):
            continue
        line = (
            f"The {what} of #{number} ran {MAX_ATTEMPTS} times, and its Review gate "
            f"never posted. Fix it or remove the pull request. {run['html_url']}"
        )
        lines.append((line, True))
        try:
            rerun(
                f"repos/{repo}/statuses/{sha}",
                *("-f", "state=failure", "-f", f"context={ALERT}"),
                *("-f", f"description=The {what} ran {MAX_ATTEMPTS} times"),
                *("-f", f"target_url={run['html_url']}"),
            )
        except subprocess.CalledProcessError:
            unmarked.append(number)
    if unmarked:
        raise Unmarked(lines, unmarked)
    return lines


def _queue(read: Api, repo: str) -> list[Entry]:
    owner, name = repo.split("/")
    out = read(
        "graphql",
        *("-f", f"query={QUERY}", "-f", f"owner={owner}", "-f", f"name={name}"),
    )
    nodes: list[Entry] = json.loads(out)["data"]["repository"]["mergeQueue"]["entries"][
        "nodes"
    ]
    return nodes


class Lost(Exception):
    """The pull request may be out of the merge queue, and no add is known to have
    landed."""


def _queued(read: Api, repo: str, number: int) -> bool | None:
    """Returns whether pull request number is in the merge queue, or None when the
    read fails."""
    owner, name = repo.split("/")
    try:
        out = read(
            "graphql",
            *("-f", f"query={QUEUED}", "-f", f"owner={owner}", "-f", f"name={name}"),
            *("-F", f"number={number}"),
        )
    except subprocess.CalledProcessError:
        return None
    pull = json.loads(out)["data"]["repository"]["pullRequest"]
    return pull["mergeQueueEntry"] is not None


def _add(read: Api, write: Api, repo: str, number: int, *args: str) -> bool:
    """Sends one add request and returns True if the pull request is in the queue
    after it, also when the request failed but landed."""
    try:
        write(*args)
        return True
    except subprocess.CalledProcessError:
        return _queued(read, repo, number) is True


def requeue(
    read: Api,
    write: Api,
    repo: str,
    entry: Entry,
    sleep: Callable[[float], None] = time.sleep,
) -> str:
    """Removes the pull request of entry from the merge queue and adds it again.
    Returns a line that names the pull request and how it went back. Raises
    CalledProcessError when the removal failed and the pull request kept its place,
    and Lost when the pull request may be out of the queue and every add failed."""
    pull = entry["pullRequest"]
    number = pull["number"]
    print(f"Requeuing #{number}", file=sys.stderr)
    try:
        write("graphql", "-f", f"query={DEQUEUE}", "-f", f"id={pull['id']}")
    except subprocess.CalledProcessError:
        # A removal that fails can still land.
        queued = _queued(read, repo, number)
        if queued is None:
            raise Lost(number) from None
        if queued:
            raise
    jump = entry["position"] == 1
    place = "at the front" if jump else "at the back"
    enqueue = (
        *("graphql", "-f", f"query={ENQUEUE}", "-f", f"id={pull['id']}"),
        *("-F", f"jump={str(jump).lower()}"),
    )
    for attempt in range(ADD_ATTEMPTS):
        if attempt:
            sleep(ADD_DELAY * attempt)
        if _add(read, write, repo, number, *enqueue):
            break
    else:
        place = "at the back through the asynchronous merge API"
        merge = (
            f"repos/{repo}/pulls/{number}/merge-async",
            *("-X", "PUT", "-f", "merge_action=merge_queue"),
            *("-f", f"sha={pull['headRefOid']}"),
        )
        if not _add(read, write, repo, number, *merge):
            raise Lost(number)
    minutes = int(STALL.total_seconds() // 60)
    return (
        f"Requeued #{number} {place}: no CI run started in {minutes} minutes. "
        f"https://github.com/{repo}/pull/{number}"
    )


def sweep(
    read: Api,
    write: Api,
    rerun: Api,
    repo: str,
    now: datetime,
    sleep: Callable[[float], None] = time.sleep,
) -> list[Line]:
    """Requeues the first stalled merge queue entry, then reruns the runs that keep a
    Review gate from posting. Returns a line for each action, and whether a person
    must act on it. Raises Unmarked with every line when rerun_gates does. Read calls
    may be retried; write and rerun calls must not be, because a write that fails can
    still land."""
    entries = _queue(read, repo)
    entry = stalled(entries, now)
    lines: list[Line] = []
    if entry is not None:
        lines.append((requeue(read, write, repo, entry, sleep), True))
    try:
        return lines + rerun_gates(read, rerun, repo, entries, now)
    except Unmarked as e:
        raise Unmarked(lines + e.lines, e.numbers) from e


def _gh(*args: str, retry: bool, token: str | None = None) -> str:
    cmd = [str(Path(__file__).parent / "gh_api.sh")] if retry else ["gh", "api"]
    env = {**os.environ, "GH_TOKEN": token} if token else None
    return subprocess.run(
        [*cmd, *args], check=True, stdout=subprocess.PIPE, text=True, env=env
    ).stdout


def main() -> None:
    repo = os.environ["GITHUB_REPOSITORY"]
    rerun_token = os.environ["RERUN_TOKEN"]

    def read(*args: str) -> str:
        return _gh(*args, retry=True)

    def write(*args: str) -> str:
        return _gh(*args, retry=False)

    def rerun(*args: str) -> str:
        return _gh(*args, retry=False, token=rerun_token)

    try:
        result = sweep(read, write, rerun, repo, datetime.now(UTC))
    except Unmarked as e:
        _print(e.lines)
        numbers = ", ".join(f"#{n}" for n in e.numbers)
        print(f"Could not post the {ALERT} status of {numbers}.", file=sys.stderr)
        sys.exit(1)
    except Lost as e:
        print(
            f"Could not requeue #{e.args[0]}: it may be out of the merge queue. "
            f"Check it and add it again by hand. https://github.com/{repo}/pull/"
            f"{e.args[0]}"
        )
        sys.exit(1)
    _print(result)


def _print(lines: list[Line]) -> None:
    for line, act in lines:
        print(line, file=sys.stdout if act else sys.stderr)


if __name__ == "__main__":
    main()
