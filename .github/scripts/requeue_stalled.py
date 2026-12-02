#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Requeues the pull request of a merge group for which GitHub started no workflow.

    python3 requeue_stalled.py

GitHub can drop the event of a new merge group: other apps add their check suites, but
no workflow starts, and the queue waits for its full check timeout. The script finds the
first entry of the main merge queue that waits for checks, has a check suite older than
STALL, and has no GitHub Actions check suite. It removes the pull request from the queue
and adds it again, which builds a new merge group with a new event. A dispatched CI run
is no substitute: it runs the jobs of a dispatch, and CodeQL skips its gate. The pull
request jumps to the front only when it was first, so no group ahead of it is built
again. When the queue refuses the add, as for a stacked pull request, the script adds it
at the back through the asynchronous merge API.

It prints one line when it requeues a pull request. A failed request exits with status
1. The token must be an App token: a queue add by GITHUB_TOKEN starts no workflow.
Environment: GH_TOKEN and GITHUB_REPOSITORY.
"""

import json
import os
import subprocess
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

# A merge group's workflows start within a minute; the queue waits 90 minutes.
STALL = timedelta(minutes=10)
ACTIONS = "github-actions"
QUERY = """query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    mergeQueue(branch: "main") {
      entries(first: 100) {
        nodes {
          position
          state
          pullRequest { id number headRefOid }
          headCommit {
            oid
            checkSuites(first: 50) { nodes { createdAt app { slug } } }
          }
        }
      }
    }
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


def stalled(entries: list[Entry], now: datetime) -> Entry | None:
    """Returns the entry with the lowest position whose merge group waits for checks,
    has a check suite created before now - STALL, and has no GitHub Actions check
    suite. A merge group with no check suite yet has no known age, so it never
    stalls."""
    for entry in sorted(entries, key=lambda e: e["position"]):
        commit = entry["headCommit"]
        if entry["state"] != "AWAITING_CHECKS" or commit is None:
            continue
        suites = commit["checkSuites"]["nodes"]
        if not suites or any(s["app"]["slug"] == ACTIONS for s in suites):
            continue
        created = min(datetime.fromisoformat(s["createdAt"]) for s in suites)
        if created <= now - STALL:
            return entry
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


def requeue(write: Api, repo: str, entry: Entry) -> str:
    """Removes the pull request of entry from the merge queue and adds it again.
    Returns a line that names the pull request and how it went back."""
    pull = entry["pullRequest"]
    write("graphql", "-f", f"query={DEQUEUE}", "-f", f"id={pull['id']}")
    jump = entry["position"] == 1
    try:
        write(
            "graphql",
            *("-f", f"query={ENQUEUE}", "-f", f"id={pull['id']}"),
            *("-F", f"jump={str(jump).lower()}"),
        )
        place = "at the front" if jump else "at the back"
    except subprocess.CalledProcessError:
        write(
            f"repos/{repo}/pulls/{pull['number']}/merge-async",
            *("-X", "PUT", "-f", "merge_action=merge_queue"),
            *("-f", f"sha={pull['headRefOid']}"),
        )
        place = "at the back through the asynchronous merge API"
    sha = entry["headCommit"]["oid"][:10]
    return (
        f"Requeued #{pull['number']} {place}: GitHub started no workflow for its "
        f"merge group {sha} in {int(STALL.total_seconds() // 60)} minutes."
    )


def sweep(read: Api, write: Api, repo: str, now: datetime) -> str | None:
    """Requeues the first stalled merge queue entry. Returns the line from requeue, or
    None when no entry stalled. Read calls may be retried; write calls must not be,
    because a write that fails can still land."""
    entry = stalled(_queue(read, repo), now)
    return None if entry is None else requeue(write, repo, entry)


def _gh(*args: str, retry: bool) -> str:
    cmd = [str(Path(__file__).parent / "gh_api.sh")] if retry else ["gh", "api"]
    return subprocess.run(
        [*cmd, *args], check=True, stdout=subprocess.PIPE, text=True
    ).stdout


def main() -> None:
    repo = os.environ["GITHUB_REPOSITORY"]
    line = sweep(
        lambda *a: _gh(*a, retry=True),
        lambda *a: _gh(*a, retry=False),
        repo,
        datetime.now(UTC),
    )
    if line is not None:
        print(line)


if __name__ == "__main__":
    main()
