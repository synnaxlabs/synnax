#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reruns the failed jobs of the CI run of a pull request, once the run ends.

    python3 rerun_ci.py <pr> <run> <attempt>

The OK job can fail while other jobs of its run are still active, and GitHub reruns no
job of an active run. So the script waits for the run to end. It stops with no rerun
when one of these becomes true:

- The pull request is closed.
- The run is not the newest CI run of the head: a push or another event started a new
  one, which a rerun of this run would cancel.
- The run is not at <attempt>: something else already restarted it. So the script
  reruns an attempt at most one time.
- The run ended without a failure, such as when a person cancelled it.

It prints one line that tells what it did. It exits with an error when a request fails
or the run does not end in time. Environment: GH_TOKEN and GITHUB_REPOSITORY.
"""

import json
import os
import sys
import time
from collections.abc import Callable
from typing import Any

import gh

FAILED = ("failure", "timed_out")
POLL = 60
POLLS = 180

Api = Callable[..., str]


def _read(api: Api, path: str, jq: str) -> Any:
    return json.loads(api(path, "--jq", f"{jq} | tojson"))


def _skip(pr: int, pull: Any, run_id: int, run: Any, attempt: int) -> str | None:
    """Returns why the run needs no rerun, or None if it needs one once it ends."""
    if pull["state"] != "open":
        return f"#{pr} is closed."
    if run is None or run["id"] != run_id:
        return f"Run {run_id} is not the newest CI run of the head of #{pr}."
    if run["run_attempt"] != attempt:
        return f"Run {run_id} already restarted: attempt {run['run_attempt']}."
    if run["status"] == "completed" and run["conclusion"] not in FAILED:
        return f"Run {run_id} ended with {run['conclusion']}."
    return None


def rerun(
    api: Api,
    write: Api,
    repo: str,
    pr: int,
    run_id: int,
    attempt: int,
    sleep: Callable[[float], None] = time.sleep,
) -> str:
    """Reruns the failed jobs of attempt of run run_id of pull request pr, once the run
    ends. Returns a line that tells what it did. The api and write arguments call `gh
    api` with their arguments and return the output."""
    for _ in range(POLLS):
        pull = _read(api, f"repos/{repo}/pulls/{pr}", "{state, sha: .head.sha}")
        run = _read(
            api,
            f"repos/{repo}/actions/workflows/ci.yaml/runs"
            f"?head_sha={pull['sha']}&event=pull_request&per_page=1",
            ".workflow_runs[0]",
        )
        skip = _skip(pr, pull, run_id, run, attempt)
        if skip is not None:
            return skip
        if run["status"] == "completed":
            write(f"repos/{repo}/actions/runs/{run_id}/rerun-failed-jobs", "-X", "POST")
            return f"Reran the failed jobs of run {run_id} of #{pr}."
        sleep(POLL)
    raise TimeoutError(f"run {run_id} did not end in {POLL * POLLS // 60} minutes")


def _write(*args: str) -> str:
    return gh.api(*args, retry=False)


def main(argv: list[str]) -> None:
    pr, run_id, attempt = map(int, argv[1:])
    print(rerun(gh.api, _write, os.environ["GITHUB_REPOSITORY"], pr, run_id, attempt))


if __name__ == "__main__":
    main(sys.argv)
