#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reruns the failed jobs of a merge group CI run one time.

    python3 rerun_merge_group.py <run_id>

Fail fast cancels a merge group run on its first failed job and dispatches this. A
flaky job then fails the group, and a person pulls the pull request and adds it again,
which builds every group behind it again. A rerun of the failed jobs keeps the groups
behind. The script waits for the run to complete, then reruns its failed jobs when all
of these are true:

- The run is a first attempt, so a run is never rerun two times.
- The queue ref of the run still points at its commit, so the queue did not destroy
  the group.
- No failed job is a check that gives the same result each time, such as lint, format,
  or generated code. A job failed when its conclusion is failure or timed_out. The jobs
  that Fail fast cancelled do not count.

It prints one line that tells what it did. Environment: GH_TOKEN and GITHUB_REPOSITORY.
"""

import json
import os
import re
import subprocess
import sys
import time
from collections.abc import Callable
from pathlib import Path
from typing import Any

FAILED = ("failure", "timed_out")
# The jobs that fail because another job failed.
NOT_CHECKS = ("OK", "Fail fast", "Wake the shepherd")
# Checks that fail the same way on a rerun. A job name is "<job>" or "<job> / <step
# job>", and a pattern must match one whole part, so "ESLint config / Test" is no lint.
STABLE = re.compile(
    r"(lint|stylelint|integration lint|format|copyright|oracle codegen|exports"
    r"|dead code|knip|suppressions|release notes|buildifier|github actions)( \(.*\))?",
    re.IGNORECASE,
)
POLL = 15
POLLS = 120

Api = Callable[..., str]
Job = dict[str, Any]


def flaky(jobs: list[Job]) -> bool:
    """Returns True if no failed job of jobs is a check that fails the same way on a
    rerun."""
    return not any(
        j["conclusion"] in FAILED
        and j["name"] not in NOT_CHECKS
        and any(STABLE.fullmatch(part) for part in j["name"].split(" / "))
        for j in jobs
    )


def _wait(api: Api, path: str, sleep: Callable[[float], None]) -> dict[str, Any]:
    for _ in range(POLLS):
        run: dict[str, Any] = json.loads(api(path))
        if run["status"] == "completed":
            return run
        sleep(POLL)
    raise TimeoutError(f"the run did not complete in {POLL * POLLS // 60} minutes")


def _queued(api: Api, repo: str, ref: str, sha: str) -> bool:
    """Returns True if the queue ref points at sha."""
    try:
        out = api(f"repos/{repo}/git/ref/heads/{ref}", "--jq", ".object.sha")
    except subprocess.CalledProcessError as e:
        # gh exits 1 for any HTTP error, and only a 404 means a destroyed group.
        if e.returncode == 1 and "HTTP 404" in (e.stderr or ""):
            return False
        raise
    return out.strip() == sha


def rerun(
    api: Api, repo: str, run_id: int, sleep: Callable[[float], None] = time.sleep
) -> str:
    """Reruns the failed jobs of run run_id if the rules allow it. Returns a line that
    tells what it did. The api argument calls `gh api` with its arguments and returns
    the output."""
    path = f"repos/{repo}/actions/runs/{run_id}"
    run = _wait(api, path, sleep)
    if run["event"] != "merge_group":
        return f"Run {run_id} is not a merge group run."
    if run["run_attempt"] != 1:
        return f"Run {run_id} is at attempt {run['run_attempt']}, so it fails."
    if run["conclusion"] == "success":
        return f"Run {run_id} passed."
    if not _queued(api, repo, run["head_branch"], run["head_sha"]):
        return f"The queue destroyed the merge group of run {run_id}."
    out = api(
        f"{path}/jobs?per_page=100",
        *("--paginate", "--jq", ".jobs[] | {name, conclusion} | tojson"),
    )
    jobs = [json.loads(line) for line in out.split("\n") if line]
    failed = [j["name"] for j in jobs if j["conclusion"] in FAILED]
    if not flaky(jobs):
        return f"Run {run_id} failed a stable check: {', '.join(failed)}."
    api(f"{path}/rerun-failed-jobs", "-X", "POST")
    return f"Reran the failed jobs of run {run_id}: {', '.join(failed) or 'none'}."


def _gh_api(*args: str) -> str:
    done = subprocess.run(
        [str(Path(__file__).parent / "gh_api.sh"), *args],
        capture_output=True,
        text=True,
    )
    print(done.stderr, end="", file=sys.stderr)
    done.check_returncode()
    return done.stdout


def main(argv: list[str]) -> None:
    print(rerun(_gh_api, os.environ["GITHUB_REPOSITORY"], int(argv[1])))


if __name__ == "__main__":
    main(sys.argv)
