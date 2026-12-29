#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reruns the rules check of each open pull request whose base is the head of a parent.

    python3 recheck_rules.py <parent_number>

The rules check of a child passes when its parent is in the merge queue or on
auto-merge. A change of that state is an event of the parent, not of the child, so the
parent's event starts this script. For each child, it reruns the newest rules job that
ran for the child's head. A queued job reads the new state of the parent, so the script
leaves it. A running job can have read the old state, and GitHub reruns no job of an
active run, so the script waits for the run to end and then reruns the job. A failed
request for one child does not stop the other children: the script then exits with
status 1 at the end. It also does so for a child whose run is still active after the
wait.
Environment: GH_TOKEN, GITHUB_REPOSITORY.
"""

import json
import os
import subprocess
import sys
import time
from collections.abc import Callable
from typing import Any

import gh

WORKFLOW = "relay.pull-request.yaml"
JOB = "Check pull request rules"
RUNS = 20
POLL = 15
POLLS = 24
# The statuses of a job that has no runner yet.
QUEUED = ("queued", "waiting", "pending", "requested")

Api = Callable[..., str]


def rules_job(api: Api, repo: str, sha: str) -> dict[str, Any] | None:
    """Returns the newest rules job that ran for sha, or None if no job ran."""
    runs = json.loads(
        api(
            f"repos/{repo}/actions/workflows/{WORKFLOW}/runs"
            f"?event=pull_request&head_sha={sha}&per_page={RUNS}",
            "--jq",
            "[.workflow_runs[].id]",
        )
    )
    # Runs of the same second come in no fixed order, and a newer run has a higher id.
    for run in sorted(runs, reverse=True):
        jobs: list[dict[str, Any]] = json.loads(
            api(
                f"repos/{repo}/actions/runs/{run}/jobs?per_page=100",
                "--jq",
                f'[.jobs[] | select(.name == "{JOB}")]',
            )
        )
        for job in jobs:
            if job["conclusion"] != "skipped":
                return job
    return None


def _children(api: Api, repo: str, ref: str) -> dict[int, str]:
    """Returns the head sha of each open pull request on ref, by number."""
    children = json.loads(
        api(
            f"repos/{repo}/pulls?state=open&base={ref}&per_page=100",
            "--jq",
            "[.[] | {number, sha: .head.sha}]",
        )
    )
    return {child["number"]: child["sha"] for child in children}


def _rerun(write: Api, repo: str, job: int) -> bool:
    """Reruns job. Returns False if its run is still active."""
    try:
        write(f"repos/{repo}/actions/jobs/{job}/rerun", "-X", "POST")
    except subprocess.CalledProcessError as e:
        stderr = e.stderr or ""
        if "HTTP 403" in stderr and "is already running" in stderr:
            return False
        raise
    return True


def recheck(
    api: Api,
    write: Api,
    repo: str,
    parent: int,
    sleep: Callable[[float], None] = time.sleep,
) -> tuple[list[int], list[int]]:
    """Reruns the rules job of each child of parent, after its active run ends. Returns
    the numbers of the children it reran and of the children that failed: a request
    failed, or the run did not end in time. A failed child does not stop the others."""
    ref = api(f"repos/{repo}/pulls/{parent}", "--jq", ".head.ref").strip()
    children = _children(api, repo, ref)
    reran: list[int] = []
    failed: list[int] = []
    for poll in range(POLLS + 1):
        active: list[int] = []
        for number, sha in children.items():
            try:
                job = rules_job(api, repo, sha)
                if job is None or job["status"] in QUEUED:
                    print(f"#{number}: no rules job to rerun", flush=True)
                    continue
                if job["status"] != "completed" or not _rerun(write, repo, job["id"]):
                    print(f"#{number}: job {job['id']} is in an active run", flush=True)
                    active.append(number)
                    continue
            except subprocess.CalledProcessError as e:
                print(f"#{number}: {e}", file=sys.stderr)
                failed.append(number)
                continue
            print(f"#{number}: reran job {job['id']}", flush=True)
            reran.append(number)
        if not active or poll == POLLS:
            break
        sleep(POLL)
        # A push or a new base during the wait starts a new check, and a rerun for the
        # old head would cancel it.
        now = _children(api, repo, ref)
        children = {number: now[number] for number in active if number in now}
    for number in active:
        print(f"#{number}: its run did not end in time", file=sys.stderr)
    return reran, failed + active


def _write(*args: str) -> str:
    """Runs gh api one time. The error of a failed call holds its stderr."""
    done = subprocess.run(["gh", "api", *args], capture_output=True, text=True)
    print(done.stderr, end="", file=sys.stderr)
    done.check_returncode()
    return done.stdout


def main() -> None:
    repo = os.environ["GITHUB_REPOSITORY"]
    _, failed = recheck(gh.api, _write, repo, int(sys.argv[1]))
    if failed:
        sys.exit(1)


if __name__ == "__main__":
    main()
