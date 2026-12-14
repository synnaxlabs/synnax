#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Removes the first merge queue entry that cannot merge, and says why on its pull
request.

    python3 pull_unmergeable.py

Under ALLGREEN, an entry whose merge group failed stays in the queue as UNMERGEABLE
until it reaches the front, and the groups behind it build on its changes. The script
looks at the UNMERGEABLE entry with the lowest position. An entry behind it can fail
only because of it, so the script never looks further. GitHub removes a stacked
pull request, one whose base is not main, only with its stack. Such an entry is
UNMERGEABLE while its parents wait ahead of it, so the script skips it then, unless it
conflicts with its parent or the CI run of its root started STACK_WAIT ago. When any
other stacked entry is first, the script comments on it once each time it enters the
queue, prints one line, and removes nothing. Otherwise it removes the entry when:

- its pull request conflicts, or the queue could build no merge group for it, or
- the Review gate or the CodeQL gate of its merge group failed, or
- the CI run of its merge group failed, and Merge - Rerun no longer reruns it: the run
  is past its first attempt, or it completed more than WAIT ago, or
- the CI run passed more than WAIT ago, so another required check failed.

It waits while the CI run is in progress, and for WAIT after it passed, since GitHub
can mark the entry again a little later. After a removal it prints one line that names
the pull request, the reason, and a link, then comments the reason on it. A dequeue
that fails can still land, so the script then reads the queue again. Environment:
GH_TOKEN and GITHUB_REPOSITORY.
"""

import json
import os
import subprocess
import sys
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from functools import cache
from pathlib import Path
from typing import Any

WAIT = timedelta(minutes=10)
# A CI run attempt of a merge group ends within this time, with a margin over the 360
# minute timeout of its Fail fast job, which lasts as long as the attempt.
STACK_WAIT = timedelta(hours=7)
FAILED = ("failure", "timed_out")
GATE_FAILED = ("FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "STARTUP_FAILURE")
NOT_CHECKS = ("OK", "Fail fast", "Wake the shepherd")
# A job that Fail fast cancels ends after Fail fast saw the failure.
CANCEL_MARGIN = timedelta(seconds=10)
QUERY = """query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    mergeQueue(branch: "main") {
      entries(first: 100) {
        nodes {
          position
          state
          enqueuedAt
          pullRequest { id number mergeable baseRefName headRefName }
          headCommit { oid }
        }
      }
    }
  }
}"""
# The gates of one merge group commit. Read for each entry in the queue query, the
# filtered check runs of every check suite exceed the resource limits of GitHub once
# the queue holds about 40 entries.
GATES = """query($owner: String!, $name: String!, $oid: GitObjectID!) {
  repository(owner: $owner, name: $name) {
    object(oid: $oid) {
      ... on Commit {
        status { context(name: "Review gate") { state } }
        checkSuites(first: 50) {
          nodes {
            checkRuns(first: 1, filterBy: {checkName: "CodeQL gate"}) {
              nodes { conclusion }
            }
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
STACKED = "<!-- queue:stacked {} -->"
DEQUEUE = """mutation($id: ID!) {
  dequeuePullRequest(input: {id: $id}) { clientMutationId }
}"""

Api = Callable[..., str]
Entry = dict[str, Any]
Run = dict[str, Any]
Job = dict[str, Any]


class CommentFailed(Exception):
    """The entry left the queue, but the comment that says why failed."""


def failed_gates(commit: dict[str, Any] | None) -> list[str]:
    """Returns the required gates that failed on a merge group commit read with GATES:
    the Review gate commit status and the CodeQL gate check run. Each is read by name,
    since a merge group commit has more checks than a page holds."""
    if commit is None:
        return []
    failed = []
    review = ((commit.get("status") or {}).get("context") or {}).get("state")
    if review in GATE_FAILED:
        failed.append("Review gate")
    suites = (commit.get("checkSuites") or {}).get("nodes", [])
    runs = [r for s in suites for r in s["checkRuns"]["nodes"]]
    if any(r["conclusion"] in GATE_FAILED for r in runs):
        failed.append("CodeQL gate")
    return failed


def _root(entry: Entry, heads: dict[str, Entry]) -> Entry | None:
    """Returns the parent on main of the stacked entry when each parent, up to that
    one, is ahead of it in the queue, or None."""
    while entry["pullRequest"]["baseRefName"] != "main":
        parent = heads.get(entry["pullRequest"]["baseRefName"])
        if parent is None or parent["position"] >= entry["position"]:
            return None
        entry = parent
    return entry


def _builds_too_long(
    root: Entry, run_of: Callable[[str], Run | None], now: datetime
) -> bool:
    """Returns True when the current attempt of the CI run of the merge group of root
    started STACK_WAIT ago or more. A root that waits for a build slot has no run."""
    commit = root["headCommit"]
    run = run_of(commit["oid"]) if commit else None
    started = run.get("run_started_at") if run else None
    if not started:
        return False
    return datetime.fromisoformat(started) <= now - STACK_WAIT


def stalled_stack(
    entries: list[Entry], run_of: Callable[[str], Run | None], now: datetime
) -> Entry | None:
    """Returns the first UNMERGEABLE entry when its pull request is stacked and does
    not wait on its stack, or None. GitHub marks a stacked entry UNMERGEABLE until the
    merge group of its stack builds. It waits on its stack when it does not conflict
    with its parent, each parent up to the root on main is ahead of it, the root can
    still merge, and the root has not built for STACK_WAIT."""
    heads = {e["pullRequest"]["headRefName"]: e for e in entries}
    for entry in sorted(entries, key=lambda e: e["position"]):
        if entry["state"] != "UNMERGEABLE":
            continue
        if entry["pullRequest"]["baseRefName"] == "main":
            return None
        if entry["pullRequest"]["mergeable"] == "CONFLICTING":
            return entry
        root = _root(entry, heads)
        if root is None or root["state"] == "UNMERGEABLE":
            return entry
        if _builds_too_long(root, run_of, now):
            return entry
    return None


def _flag_stack(read: Api, write: Api, repo: str, entry: Entry) -> str | None:
    """Comments once on a stacked entry that holds the queue, each time it enters the
    queue. Returns a line that names it, or None when an earlier run already commented
    on this queue entry."""
    pull = entry["pullRequest"]
    mark = STACKED.format(entry["enqueuedAt"])
    marks = read(
        f"repos/{repo}/issues/{pull['number']}/comments",
        "--paginate",
        "--jq",
        f'.[] | select(.body | startswith("{mark}")) | .id',
    )
    if marks.strip():
        return None
    why = (
        f"It is stacked on `{pull['baseRefName']}` and cannot merge, so the entries "
        "behind it wait. GitHub removes it only with its stack."
    )
    held = f"#{pull['number']} holds the merge queue at position {entry['position']}."
    line = f"{held} {why}"
    body = f"{mark}\n{why} Fix the stack, or remove the stack from the queue."
    try:
        write(f"repos/{repo}/issues/{pull['number']}/comments", "-f", f"body={body}")
    except subprocess.CalledProcessError as e:
        raise CommentFailed(line) from e
    return line


def choose(
    entries: list[Entry],
    run_of: Callable[[str], Run | None],
    gates_of: Callable[[str], list[str]],
    now: datetime,
) -> tuple[Entry, Run | None] | None:
    """Returns the entry to remove and the CI run of its merge group, or None. run_of
    returns the newest CI run of a commit, or None when it has none. gates_of returns
    the required gates that failed on a commit."""
    for entry in sorted(entries, key=lambda e: e["position"]):
        if entry["state"] != "UNMERGEABLE":
            continue
        # GitHub removes a stacked pull request only with the stack, and the API
        # cannot remove it alone.
        if entry["pullRequest"]["baseRefName"] != "main":
            return None
        commit = entry["headCommit"]
        if entry["pullRequest"]["mergeable"] == "CONFLICTING" or commit is None:
            return entry, None
        if gates_of(commit["oid"]):
            return entry, None
        run = run_of(commit["oid"])
        if run is None or run["status"] != "completed":
            return None
        recent = datetime.fromisoformat(run["updated_at"]) > now - WAIT
        if recent and (run["conclusion"] == "success" or run["run_attempt"] == 1):
            return None
        return entry, run
    return None


def failed_jobs(jobs: list[Job]) -> list[str]:
    """Returns the jobs that failed the run: each failed or timed out job, and each
    cancelled job with a runner that ended before Fail fast cancelled the run, such as
    a job at its timeout."""
    ends = [j["completed_at"] for j in jobs if j["name"] == "Fail fast"]
    stop = ends[0] if ends else None
    out = []
    for j in jobs:
        if j["name"] in NOT_CHECKS:
            continue
        if j["conclusion"] in FAILED or (
            j["conclusion"] == "cancelled"
            and j["runner_id"]
            and stop is not None
            and j["completed_at"]
            and datetime.fromisoformat(j["completed_at"])
            < datetime.fromisoformat(stop) - CANCEL_MARGIN
        ):
            out.append(j["name"])
    return out


def _named(failed: list[str]) -> str:
    more = f" (+{len(failed) - 1} more)" if len(failed) > 1 else ""
    return f"`{failed[0]}` failed{more}"


def reason(run: Run | None, gates: list[str], failed: list[str]) -> str:
    """Returns the reason to post for the removal of an entry, as a short clause. gates
    holds the required gates that failed on its merge group commit."""
    if run is None and gates:
        return f"{' and '.join(f'`{g}`' for g in gates)} failed"
    if run is None:
        return "conflicts with main or an entry ahead"
    if run["conclusion"] == "success":
        return "CI passed, but another required check failed"
    if failed:
        return _named(failed)
    return f"CI ended `{run['conclusion']}`"


def _queued(read: Api, repo: str, number: int) -> bool:
    owner, name = repo.split("/")
    out = read(
        "graphql",
        *("-f", f"query={QUEUED}", "-f", f"owner={owner}", "-f", f"name={name}"),
        *("-F", f"number={number}"),
    )
    pull = json.loads(out)["data"]["repository"]["pullRequest"]
    return pull["mergeQueueEntry"] is not None


def sweep(read: Api, write: Api, repo: str, now: datetime) -> str | None:
    """Removes the entry that choose picks and comments the reason, or flags a stacked
    entry that holds the queue. Returns a line that names it, or None. Raises
    CommentFailed, with the line, when only the comment failed. Read calls may be
    retried; write calls must not be."""
    owner, name = repo.split("/")
    out = read(
        "graphql",
        *("-f", f"query={QUERY}", "-f", f"owner={owner}", "-f", f"name={name}"),
    )
    entries = json.loads(out)["data"]["repository"]["mergeQueue"]["entries"]["nodes"]

    def run_of(sha: str) -> Run | None:
        runs = read(
            f"repos/{repo}/actions/workflows/ci.yaml/runs?head_sha={sha}"
            "&event=merge_group&per_page=1",
            *("--jq", ".workflow_runs[0]"),
        )
        return json.loads(runs) if runs.strip() not in ("", "null") else None

    @cache
    def gates_of(sha: str) -> list[str]:
        out = read(
            "graphql",
            *("-f", f"query={GATES}", "-f", f"owner={owner}", "-f", f"name={name}"),
            *("-f", f"oid={sha}"),
        )
        return failed_gates(json.loads(out)["data"]["repository"]["object"])

    stack = stalled_stack(entries, run_of, now)
    if stack is not None:
        return _flag_stack(read, write, repo, stack)
    chosen = choose(entries, run_of, gates_of, now)
    if chosen is None:
        return None
    entry, run = chosen
    failed: list[str] = []
    if run is not None and run["conclusion"] != "success":
        jobs = read(
            f"repos/{repo}/actions/runs/{run['id']}/jobs?filter=latest&per_page=100",
            "--paginate",
            "--jq",
            ".jobs[] | {name, conclusion, runner_id, completed_at} | tojson",
        )
        failed = failed_jobs([json.loads(j) for j in jobs.split("\n") if j])
    pull = entry["pullRequest"]
    commit = entry["headCommit"]
    gates = gates_of(commit["oid"]) if commit and run is None else []
    why = reason(run, gates, failed)
    try:
        write("graphql", "-f", f"query={DEQUEUE}", "-f", f"id={pull['id']}")
    except subprocess.CalledProcessError:
        if _queued(read, repo, pull["number"]):
            raise
    url = run["html_url"] if run else f"https://github.com/{repo}/pull/{pull['number']}"
    line = f"Removed #{pull['number']}: {why}. {url}"
    names = ", ".join(f"`{j}`" for j in failed)
    seen = f" Failed jobs: {names}." if len(failed) > 1 else ""
    see = f" See [run {run['id']}]({run['html_url']})." if run else ""
    body = (
        "<!-- queue:pull -->\nRemoved from the merge queue at position "
        f"{entry['position']}: {why}.{seen}{see} Fix it, then add the pull request to "
        "the queue again."
    )
    try:
        write(f"repos/{repo}/issues/{pull['number']}/comments", "-f", f"body={body}")
    except subprocess.CalledProcessError as e:
        raise CommentFailed(line) from e
    return line


def _gh(*args: str, retry: bool) -> str:
    cmd = [str(Path(__file__).parent / "gh_api.sh")] if retry else ["gh", "api"]
    return subprocess.run(
        [*cmd, *args], check=True, stdout=subprocess.PIPE, text=True
    ).stdout


def main() -> None:
    try:
        line = sweep(
            lambda *a: _gh(*a, retry=True),
            lambda *a: _gh(*a, retry=False),
            os.environ["GITHUB_REPOSITORY"],
            datetime.now(UTC),
        )
    except CommentFailed as e:
        print(f"{e.args[0]} The comment on the pull request failed.")
        sys.exit(1)
    if line is not None:
        print(line)


if __name__ == "__main__":
    main()
