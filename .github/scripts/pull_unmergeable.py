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
only because of it, so the script never looks further. A stacked pull request, one
whose base is not main, is UNMERGEABLE while its parents wait ahead of it, so the
script skips it then, unless it conflicts with its parent or the CI run of its root
started STACK_WAIT ago. When no entry ahead of it has its base as head, it is
orphaned and can never merge, so the script removes it. The API removes the lowest
layer of a stack alone, with the layers stacked on it, but can refuse a higher layer.
When it refuses, or any other stacked entry is first, the script comments on the entry
once each time it enters the queue, prints one line, and removes nothing. Otherwise it
removes the entry when:

- its pull request conflicts, or the queue could build no merge group for it, or
- the Review gate or the CodeQL gate of its merge group failed, or
- the CI run of its merge group failed a check in stable_checks.py, which no rerun
  fixes, and the nearest group ahead that ran the check passed it, or no group ahead
  ran it. Else an entry ahead can be the cause, so the script waits for it, or
- the CI run failed in another way, and Merge - Rerun no longer reruns it: the run is
  past its first attempt, or it completed more than WAIT ago, or
- the CI run passed more than WAIT ago, so another required check failed.

When each failed job of the CI run is in INFRA, the script reruns the failed jobs in
place of a removal, up to attempt MAX_ATTEMPTS. It waits while the CI run is in
progress, and for WAIT after it passed, since GitHub can mark the entry again a little
later. After a removal it comments the reason on the pull request. A dequeue that
fails can still land, so the script then reads the queue again. It prints to stdout
only a line that a person must act on, and the other lines to stderr. Relay - Queue
posts that line to Slack only on its schedule, so a run that Merge - Rerun started
leaves a stacked entry that holds the queue to the next scheduled run. Environment:
GH_TOKEN, RERUN_TOKEN (a token that can rerun jobs), GITHUB_EVENT_NAME, and
GITHUB_REPOSITORY.
"""

import json
import os
import subprocess
import sys
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from functools import cache
from pathlib import Path
from typing import Any, NamedTuple

# python3 -I leaves the folder of the script out of the path.
sys.path.insert(0, str(Path(__file__).parent))

import stable_checks
from stable_checks import Check

WAIT = timedelta(minutes=10)
# A CI run attempt of a merge group ends within this time, with a margin over the 360
# minute timeout of its Fail fast job, which lasts as long as the attempt.
STACK_WAIT = timedelta(hours=7)
FAILED = ("failure", "timed_out")
GATE_FAILED = ("FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "STARTUP_FAILURE")
NOT_CHECKS = ("OK", "Fail fast", "Wake the shepherd")
# Jobs that run no check, so their failure is a fault of the CI system. A job name is
# "<job>" or "<workflow job> / <job>".
INFRA = ("Wait for turn",)
MAX_ATTEMPTS = 3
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


class Line(NamedTuple):
    """A line that tells what a sweep did. act is True when a person must act on it."""

    text: str
    act: bool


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
) -> tuple[Entry, bool] | None:
    """Returns the first UNMERGEABLE entry when its pull request is stacked and does
    not wait on its stack, and True when it is orphaned, or None. GitHub marks a
    stacked entry UNMERGEABLE until the merge group of its stack builds. It is orphaned
    when no entry ahead of it has its base as head, as after its parent merged into
    another branch. It waits on its stack when it does not conflict with its parent,
    each parent up to the root on main is ahead of it, the root can still merge, and
    the root has not built for STACK_WAIT."""
    heads = {e["pullRequest"]["headRefName"]: e for e in entries}
    for entry in sorted(entries, key=lambda e: e["position"]):
        if entry["state"] != "UNMERGEABLE":
            continue
        base = entry["pullRequest"]["baseRefName"]
        if base == "main":
            return None
        parent = heads.get(base)
        if parent is None or parent["position"] >= entry["position"]:
            return entry, True
        if entry["pullRequest"]["mergeable"] == "CONFLICTING":
            return entry, False
        root = _root(entry, heads)
        if root is None or root["state"] == "UNMERGEABLE":
            return entry, False
        if _builds_too_long(root, run_of, now):
            return entry, False
    return None


def _flag_stack(read: Api, write: Api, repo: str, entry: Entry) -> Line | None:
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
    return Line(line, act=True)


def _at_fault(
    check: Check,
    ahead: list[Entry],
    run_of: Callable[[str], Run | None],
    jobs_of: Callable[[int], list[Job]],
) -> bool:
    """Returns True when no entry in ahead can be the cause of the failed check. A merge
    group holds the changes of each group ahead of it, so the nearest one that ran the
    check decides."""
    for entry in sorted(ahead, key=lambda e: e["position"], reverse=True):
        commit = entry["headCommit"]
        run = run_of(commit["oid"]) if commit else None
        if run is None:
            return False
        jobs = jobs_of(run["id"])
        # GitHub can mark this entry UNMERGEABLE a little later.
        if stable_checks.failed(jobs):
            return False
        passed = stable_checks.passed(check, run, jobs)
        if passed is not None:
            return passed
    return True


def choose(
    entries: list[Entry],
    run_of: Callable[[str], Run | None],
    gates_of: Callable[[str], list[str]],
    jobs_of: Callable[[int], list[Job]],
    now: datetime,
) -> tuple[Entry, Run | None] | None:
    """Returns the entry to remove and the CI run of its merge group, or None. run_of
    returns the newest CI run of a commit, or None when it has none. gates_of returns
    the required gates that failed on a commit. jobs_of returns the jobs of a run."""
    for entry in sorted(entries, key=lambda e: e["position"]):
        if entry["state"] != "UNMERGEABLE":
            continue
        # stalled_stack handles a stacked entry.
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
        if run["conclusion"] != "success" and (
            checks := stable_checks.failed(jobs_of(run["id"]))
        ):
            ahead = [e for e in entries if e["position"] < entry["position"]]
            if any(_at_fault(c, ahead, run_of, jobs_of) for c in checks):
                return entry, run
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


def infra_only(failed: list[str]) -> bool:
    """Returns True when failed holds jobs and each is a job in INFRA."""
    return bool(failed) and all(f.split(" / ")[-1] in INFRA for f in failed)


def _named(failed: list[str]) -> str:
    more = f" (+{len(failed) - 1} more)" if len(failed) > 1 else ""
    return f"`{failed[0]}` failed{more}"


def reason(
    run: Run | None, gates: list[str], failed: list[str], checks: list[Check]
) -> str:
    """Returns the reason to post for the removal of an entry, as a short clause. gates
    holds the required gates that failed on its merge group commit, and checks the
    failed checks that no rerun fixes."""
    if run is None and gates:
        return f"{' and '.join(f'`{g}`' for g in gates)} failed"
    if run is None:
        return "conflicts with main or an entry ahead"
    if run["conclusion"] == "success":
        return "CI passed, but another required check failed"
    if checks:
        steps = " and ".join(dict.fromkeys(f"`{c.step}`" for c in checks))
        jobs = list(dict.fromkeys([*(c.job for c in checks), *failed]))
        return f"{_named(jobs)} at {steps}, which a rerun cannot fix"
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


def _remove(
    read: Api, write: Api, repo: str, entry: Entry, line: str, body: str
) -> Line:
    """Removes entry from the queue and comments body on its pull request."""
    pull = entry["pullRequest"]
    try:
        write("graphql", "-f", f"query={DEQUEUE}", "-f", f"id={pull['id']}")
    except subprocess.CalledProcessError:
        if _queued(read, repo, pull["number"]):
            raise
    try:
        write(f"repos/{repo}/issues/{pull['number']}/comments", "-f", f"body={body}")
    except subprocess.CalledProcessError as e:
        raise CommentFailed(line) from e
    return Line(line, act=False)


def _remove_orphan(read: Api, write: Api, repo: str, entry: Entry) -> Line:
    pull = entry["pullRequest"]
    url = f"https://github.com/{repo}/pull/{pull['number']}"
    line = f"Removed #{pull['number']}: no parent ahead of it in the queue. {url}"
    body = (
        "<!-- queue:pull -->\nRemoved from the merge queue at position "
        f"{entry['position']}: it is stacked on `{pull['baseRefName']}`, and no "
        "pull request ahead of it in the queue has that branch, so it cannot merge. "
        "The pull requests stacked on it left the queue with it. If its parent "
        "merged, retarget it to `main`. If not, add its parent to the queue first. "
        "Then add it to the queue again."
    )
    return _remove(read, write, repo, entry, line, body)


def sweep(
    read: Api, write: Api, rerun: Api, repo: str, now: datetime, *, flag: bool = True
) -> Line | None:
    """Removes the entry that choose picks and comments the reason, reruns its CI run
    when only jobs in INFRA failed, or removes or flags a stacked entry that holds the
    queue. It flags no entry when flag is False. Returns a line that tells what it did,
    or None. Raises CommentFailed, with the line, when only the comment failed. Read
    calls may be retried; write calls and rerun calls must not be."""
    owner, name = repo.split("/")
    out = read(
        "graphql",
        *("-f", f"query={QUERY}", "-f", f"owner={owner}", "-f", f"name={name}"),
    )
    entries = json.loads(out)["data"]["repository"]["mergeQueue"]["entries"]["nodes"]

    @cache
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

    @cache
    def jobs_of(run_id: int) -> list[Job]:
        out = read(
            f"repos/{repo}/actions/runs/{run_id}/jobs?filter=latest&per_page=100",
            *("--paginate", "--jq", stable_checks.JOBS),
        )
        return [json.loads(j) for j in out.split("\n") if j]

    stack = stalled_stack(entries, run_of, now)
    if stack is not None:
        entry, orphan = stack
        if orphan:
            try:
                return _remove_orphan(read, write, repo, entry)
            except subprocess.CalledProcessError:
                print(
                    f"The dequeue of #{entry['pullRequest']['number']} failed.",
                    file=sys.stderr,
                )
        return _flag_stack(read, write, repo, entry) if flag else None
    chosen = choose(entries, run_of, gates_of, jobs_of, now)
    if chosen is None:
        return None
    entry, run = chosen
    pull = entry["pullRequest"]
    failed: list[str] = []
    checks: list[Check] = []
    if run is not None and run["conclusion"] != "success":
        failed = failed_jobs(jobs_of(run["id"]))
        checks = stable_checks.failed(jobs_of(run["id"]))
        if infra_only(failed) and run["run_attempt"] < MAX_ATTEMPTS:
            rerun(
                f"repos/{repo}/actions/runs/{run['id']}/rerun-failed-jobs", "-X", "POST"
            )
            return Line(
                f"Reran the failed jobs of #{pull['number']}: {_named(failed)}. "
                f"{run['html_url']}",
                act=False,
            )
    commit = entry["headCommit"]
    gates = gates_of(commit["oid"]) if commit and run is None else []
    why = reason(run, gates, failed, checks)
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
    return _remove(read, write, repo, entry, line, body)


def _gh(*args: str, retry: bool, token: str | None = None) -> str:
    cmd = [str(Path(__file__).parent / "gh_api.sh")] if retry else ["gh", "api"]
    env = {**os.environ, "GH_TOKEN": token} if token else None
    return subprocess.run(
        [*cmd, *args], check=True, stdout=subprocess.PIPE, text=True, env=env
    ).stdout


def main() -> None:
    rerun_token = os.environ["RERUN_TOKEN"]
    try:
        line = sweep(
            lambda *a: _gh(*a, retry=True),
            lambda *a: _gh(*a, retry=False),
            lambda *a: _gh(*a, retry=False, token=rerun_token),
            os.environ["GITHUB_REPOSITORY"],
            datetime.now(UTC),
            flag=os.environ.get("GITHUB_EVENT_NAME") != "workflow_dispatch",
        )
    except CommentFailed as e:
        print(f"{e.args[0]} The comment on the pull request failed.")
        sys.exit(1)
    if line is not None:
        print(line.text, file=sys.stdout if line.act else sys.stderr)


if __name__ == "__main__":
    main()
