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

When no group stalled, it looks for the first entry that waits for checks, has no
Review gate status, and whose Relay - Merge group run failed. A network fault can fail
the relay, and then the gate never runs. It reruns the relay up to attempt
MAX_ATTEMPTS. A rerun is safe: a second gate run posts the same status. When the last
attempt failed less than STALL ago, it prints a line that a person must act on.

It prints one line when it requeues a pull request. It retries a failed add; when the
pull request may be out of the queue, it prints a line that names it and exits with
status 1. Any other failed request also exits with status 1. The token must be an App
token: a queue add by GITHUB_TOKEN starts no workflow. Environment: GH_TOKEN,
RERUN_TOKEN (a token that can rerun jobs), and GITHUB_REPOSITORY.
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


def _relay_run(read: Api, repo: str, sha: str) -> Run | None:
    out = read(
        f"repos/{repo}/actions/workflows/relay.merge-group.yaml/runs?head_sha={sha}"
        "&event=merge_group&per_page=1",
        *("--jq", ".workflow_runs[0]"),
    )
    run: Run | None = json.loads(out) if out.strip() not in ("", "null") else None
    return run


def rerun_relay(
    read: Api, rerun: Api, repo: str, entries: list[Entry], now: datetime
) -> tuple[str, bool] | None:
    """Reruns the failed Relay - Merge group run of the first entry in ungated, below
    attempt MAX_ATTEMPTS. Returns a line and whether a person must act on it, or None
    when no relay run failed."""
    for entry in ungated(entries):
        run = _relay_run(read, repo, entry["headCommit"]["oid"])
        if run is None or run["status"] != "completed":
            continue
        if run["conclusion"] not in FAILED:
            continue
        number = entry["pullRequest"]["number"]
        if run["run_attempt"] < MAX_ATTEMPTS:
            rerun(
                f"repos/{repo}/actions/runs/{run['id']}/rerun-failed-jobs", "-X", "POST"
            )
            return f"Reran the failed relay of #{number}. {run['html_url']}", False
        if datetime.fromisoformat(run["updated_at"]) <= now - STALL:
            continue
        return (
            f"The relay of #{number} failed {MAX_ATTEMPTS} times, so its Review gate "
            f"never ran. Fix it or remove the pull request. {run['html_url']}",
            True,
        )
    return None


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
) -> tuple[str, bool] | None:
    """Requeues the first stalled merge queue entry, or else reruns the first failed
    relay. Returns a line and whether a person must act on it, or None when it did
    nothing. Read calls may be retried; write and rerun calls must not be, because a
    write that fails can still land."""
    entries = _queue(read, repo)
    entry = stalled(entries, now)
    if entry is not None:
        return requeue(read, write, repo, entry, sleep), True
    return rerun_relay(read, rerun, repo, entries, now)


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
    except Lost as e:
        print(
            f"Could not requeue #{e.args[0]}: it may be out of the merge queue. "
            f"Check it and add it again by hand. https://github.com/{repo}/pull/"
            f"{e.args[0]}"
        )
        sys.exit(1)
    if result is not None:
        line, act = result
        print(line, file=sys.stdout if act else sys.stderr)


if __name__ == "__main__":
    main()
