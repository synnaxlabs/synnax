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
only because of it, so the script never looks further. It removes the entry when:

- its pull request conflicts, or the queue could build no merge group for it, or
- the CI run of its merge group failed, and Merge - Rerun no longer reruns it: the run
  is past its first attempt, or it completed more than WAIT ago, or
- the CI run passed, so another required check failed.

It waits while the CI run is in progress. After a removal it comments the reason on
the pull request, and prints one line that names it. Environment: GH_TOKEN and
GITHUB_REPOSITORY.
"""

import json
import os
import subprocess
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

WAIT = timedelta(minutes=10)
FAILED = ("failure", "timed_out")
NOT_CHECKS = ("OK", "Fail fast", "Wake the shepherd")
QUERY = """query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    mergeQueue(branch: "main") {
      entries(first: 100) {
        nodes {
          position
          state
          pullRequest { id number mergeable }
          headCommit { oid }
        }
      }
    }
  }
}"""
DEQUEUE = """mutation($id: ID!) {
  dequeuePullRequest(input: {id: $id}) { clientMutationId }
}"""

Api = Callable[..., str]
Entry = dict[str, Any]
Run = dict[str, Any]


def choose(
    entries: list[Entry], run_of: Callable[[str], Run | None], now: datetime
) -> tuple[Entry, Run | None] | None:
    """Returns the entry to remove and the CI run of its merge group, or None. run_of
    returns the newest CI run of a commit, or None when it has none."""
    for entry in sorted(entries, key=lambda e: e["position"]):
        if entry["state"] != "UNMERGEABLE":
            continue
        commit = entry["headCommit"]
        if entry["pullRequest"]["mergeable"] == "CONFLICTING" or commit is None:
            return entry, None
        run = run_of(commit["oid"])
        if run is None or run["status"] != "completed":
            return None
        completed = datetime.fromisoformat(run["updated_at"])
        if (
            run["conclusion"] != "success"
            and run["run_attempt"] == 1
            and completed > now - WAIT
        ):
            return None
        return entry, run
    return None


def reason(run: Run | None, failed: list[str]) -> str:
    """Returns the reason to post for the removal of an entry."""
    if run is None:
        return "It conflicts with `main` or with an entry ahead of it in the queue."
    if run["conclusion"] == "success":
        return (
            f"CI passed in [run {run['id']}]({run['html_url']}), so another required "
            "check, such as the Review gate, failed."
        )
    jobs = ", ".join(f"`{j}`" for j in failed) or "no job (the run was cancelled)"
    return (
        f"CI failed in [run {run['id']}]({run['html_url']}) on attempt "
        f"{run['run_attempt']}. Failed: {jobs}."
    )


def sweep(read: Api, write: Api, repo: str, now: datetime) -> str | None:
    """Removes the entry that choose picks and comments the reason. Returns a line
    that names it, or None. Read calls may be retried; write calls must not be."""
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

    chosen = choose(entries, run_of, now)
    if chosen is None:
        return None
    entry, run = chosen
    failed: list[str] = []
    if run is not None and run["conclusion"] != "success":
        jobs = read(
            f"repos/{repo}/actions/runs/{run['id']}/jobs?filter=latest&per_page=100",
            *("--paginate", "--jq", ".jobs[] | {name, conclusion} | tojson"),
        )
        failed = [
            j["name"]
            for j in map(json.loads, filter(None, jobs.split("\n")))
            if j["conclusion"] in FAILED and j["name"] not in NOT_CHECKS
        ]
    pull = entry["pullRequest"]
    why = reason(run, failed)
    write("graphql", "-f", f"query={DEQUEUE}", "-f", f"id={pull['id']}")
    body = (
        "<!-- queue:pull -->\nRemoved from the merge queue at position "
        f"{entry['position']}. {why} Fix it, then add the pull request to the queue "
        "again."
    )
    write(f"repos/{repo}/issues/{pull['number']}/comments", "-f", f"body={body}")
    return f"Removed #{pull['number']} from the merge queue. {why}"


def _gh(*args: str, retry: bool) -> str:
    cmd = [str(Path(__file__).parent / "gh_api.sh")] if retry else ["gh", "api"]
    return subprocess.run(
        [*cmd, *args], check=True, stdout=subprocess.PIPE, text=True
    ).stdout


def main() -> None:
    line = sweep(
        lambda *a: _gh(*a, retry=True),
        lambda *a: _gh(*a, retry=False),
        os.environ["GITHUB_REPOSITORY"],
        datetime.now(UTC),
    )
    if line is not None:
        print(line)


if __name__ == "__main__":
    main()
