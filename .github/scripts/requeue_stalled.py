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
again. When the queue refuses the add, the script adds it at the back through the
asynchronous merge API. It skips a stacked pull request, one whose base is not main.
The API removes the lowest layer of a stack, but the pull requests stacked on it leave
the queue with it, and it can refuse a higher layer.

It prints one line when it requeues a pull request. It retries a failed add; when the
pull request may be out of the queue, it prints a line that names it and exits with
status 1. Any other failed request also exits with status 1. The token must be an App
token: a queue add by GITHUB_TOKEN starts no workflow. Environment: GH_TOKEN and
GITHUB_REPOSITORY.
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
    repo: str,
    now: datetime,
    sleep: Callable[[float], None] = time.sleep,
) -> str | None:
    """Requeues the first stalled merge queue entry. Returns the line from requeue, or
    None when no entry stalled. Read calls may be retried; write calls must not be,
    because a write that fails can still land."""
    entry = stalled(_queue(read, repo), now)
    return None if entry is None else requeue(read, write, repo, entry, sleep)


def _gh(*args: str, retry: bool) -> str:
    cmd = [str(Path(__file__).parent / "gh_api.sh")] if retry else ["gh", "api"]
    return subprocess.run(
        [*cmd, *args], check=True, stdout=subprocess.PIPE, text=True
    ).stdout


def main() -> None:
    repo = os.environ["GITHUB_REPOSITORY"]

    def read(*args: str) -> str:
        return _gh(*args, retry=True)

    def write(*args: str) -> str:
        return _gh(*args, retry=False)

    try:
        line = sweep(read, write, repo, datetime.now(UTC))
    except Lost as e:
        print(
            f"Could not requeue #{e.args[0]}: it may be out of the merge queue. "
            f"Check it and add it again by hand. https://github.com/{repo}/pull/"
            f"{e.args[0]}"
        )
        sys.exit(1)
    if line is not None:
        print(line)


if __name__ == "__main__":
    main()
