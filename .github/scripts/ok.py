#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Decides the OK check of a pull request on a release branch.

Waits for every other workflow run of the pull request on its head commit, then exits 0
when each one passed and 1 when one failed, was cancelled, or did not finish in time.
Commit statuses from apps, such as Vercel and the Review gate, are not workflow runs,
so they do not count. Usage: ok.py <full commit SHA> <pull request number> <head
repository> <head branch> <own workflow path>.
"""

import http.client
import json
import os
import re
import sys
import time
import urllib.request
from collections.abc import Callable
from dataclasses import dataclass

PASSED = {"success", "skipped", "neutral"}
# Workflow runs of one event start together, but GitHub can list a run a few seconds
# after the others.
SETTLE_SECONDS = 60
POLL_SECONDS = 30
TIMEOUT_SECONDS = 170 * 60
PER_PAGE = 100


@dataclass
class Verdict:
    state: str
    lines: list[str]


@dataclass
class PullRequest:
    number: int
    head_repo: str
    head_branch: str

    def owns(self, run: dict) -> bool:
        """Reports whether the pull request started the run. GitHub lists no pull
        requests on a run from a fork, so the head branch decides those."""
        if run["pull_requests"]:
            return any(pr["number"] == self.number for pr in run["pull_requests"])
        return (
            run["head_repository"]["full_name"] == self.head_repo
            and run["head_branch"] == self.head_branch
        )


def latest(runs: list[dict], pr: PullRequest, own_path: str) -> list[dict]:
    """Keeps the newest run of each workflow that the pull request started, other than
    the OK workflow."""
    newest: dict[int, dict] = {}
    for run in runs:
        if run["path"] == own_path or not pr.owns(run):
            continue
        held = newest.get(run["workflow_id"])
        if held is None or run["id"] > held["id"]:
            newest[run["workflow_id"]] = run
    return sorted(newest.values(), key=lambda run: run["name"])


def decide(runs: list[dict]) -> Verdict:
    """Returns failure if a run failed, pending if a run is open, else success."""
    failed = [
        r for r in runs if r["status"] == "completed" and r["conclusion"] not in PASSED
    ]
    if failed:
        return Verdict(
            "failure",
            [f"{r['name']}: {r['conclusion']} {r['html_url']}" for r in failed],
        )
    pending = [r for r in runs if r["status"] != "completed"]
    if pending:
        return Verdict("pending", [f"{r['name']}: {r['status']}" for r in pending])
    return Verdict("success", [f"{r['name']}: {r['conclusion']}" for r in runs])


def wait(
    fetch: Callable[[], list[dict]],
    pr: PullRequest,
    own_path: str,
    clock: Callable[[], float],
    sleep: Callable[[float], None],
    log: Callable[[str], None],
) -> bool:
    """Polls until the verdict is final. A success counts only after the settle time,
    and only when the set of runs did not change since the last poll. A failed API
    call is retried at the next poll."""
    start = clock()
    seen: set[int] | None = None
    verdict = Verdict("pending", ["no response from the GitHub API"])
    while True:
        ids = None
        try:
            runs = latest(fetch(), pr, own_path)
            verdict = decide(runs)
            ids = {run["id"] for run in runs}
        except (OSError, http.client.HTTPException, ValueError, KeyError) as error:
            log(f"retrying after the GitHub API failed: {error}")
        settled = ids is not None and ids == seen
        settled = settled and clock() - start >= SETTLE_SECONDS
        if ids is not None and (
            verdict.state == "failure" or (verdict.state == "success" and settled)
        ):
            log(f"{verdict.state}: {len(ids)} workflow runs")
            for line in verdict.lines:
                log(f"  {line}")
            return verdict.state == "success"
        if clock() - start >= TIMEOUT_SECONDS:
            log(f"failure: timed out after {TIMEOUT_SECONDS // 60} minutes")
            for line in verdict.lines:
                log(f"  {line}")
            return False
        seen = ids
        sleep(POLL_SECONDS)


def fetch_runs(repo: str, sha: str, token: str) -> list[dict]:
    runs: list[dict] = []
    page = 1
    while True:
        url = (
            f"https://api.github.com/repos/{repo}/actions/runs"
            f"?head_sha={sha}&event=pull_request&per_page={PER_PAGE}&page={page}"
        )
        request = urllib.request.Request(
            url,
            headers={
                "Accept": "application/vnd.github+json",
                "Authorization": f"Bearer {token}",
                "X-GitHub-Api-Version": "2022-11-28",
            },
        )
        with urllib.request.urlopen(request, timeout=30) as response:
            body = json.load(response)
        runs.extend(body["workflow_runs"])
        if len(body["workflow_runs"]) < PER_PAGE:
            return runs
        page += 1


def main(argv: list[str]) -> int:
    if (
        len(argv) != 6
        or not re.fullmatch(r"[0-9a-f]{40}", argv[1])
        or not argv[2].isdigit()
    ):
        print(
            "usage: ok.py <full commit SHA> <pull request number> <head repository> "
            "<head branch> <own workflow path>",
            file=sys.stderr,
        )
        return 2
    sha, number, head_repo, head_branch, own_path = argv[1:]
    repo = os.environ["GITHUB_REPOSITORY"]
    token = os.environ["GH_TOKEN"]
    ok = wait(
        lambda: fetch_runs(repo, sha, token),
        PullRequest(int(number), head_repo, head_branch),
        own_path,
        time.monotonic,
        time.sleep,
        lambda line: print(line, flush=True),
    )
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))
