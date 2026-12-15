#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints the line of a Slack post that says which jobs of a run failed, or no text.

    python3 failed_jobs.py <run ID>

When agent jobs stopped at a usage limit or a rejected login, it names those jobs and
how to run them again. So call it only from a report that posts when nothing runs them
again. Else it names the failed jobs, less the gates that fail for another job. It names
at most MAX_NAMES jobs and counts the rest. Environment: GH_TOKEN and GITHUB_REPOSITORY.
"""

import json
import os
import sys
from collections.abc import Callable
from typing import Any

import gh
from triage_failures import FAILED, GATES, TIMED_OUT

Api = Callable[..., str]
Job = dict[str, Any]

MAX_NAMES = 3
# The step of agent.yaml that takes the seat of a stopped job out of the pool, and what
# stopped the job.
STOPS = {
    "Leave the pool until the usage limit resets": "at a usage limit",
    "Leave the pool until a person renews the login": "when Claude rejected the login",
}
RERUN = "To run the work again, rerun the failed jobs of the run."


def read(api: Api, repo: str, path: str) -> list[Job]:
    """Returns the failed jobs at path, a jobs endpoint of a run of repo. A job that
    reached its timeout ends cancelled, and only its annotation tells it from a job that
    a person or the relay cancelled."""

    def timed_out(job: Job) -> bool:
        if job["conclusion"] != "cancelled" or not job["runner_id"]:
            return False
        notes = f"repos/{repo}/check-runs/{job['id']}/annotations"
        return TIMED_OUT in api(notes, "--jq", ".[].message")

    jq = """.jobs[] | {id, name, conclusion, runner_id,
      passed: [.steps[]? | select(.conclusion == "success") | .name]} | tojson"""
    out = api(f"repos/{repo}/{path}", "--paginate", "--jq", jq)
    jobs = [json.loads(line) for line in out.splitlines()]
    return [j for j in jobs if j["conclusion"] in FAILED or timed_out(j)]


def names(jobs: list[Job]) -> str:
    shown = [j["name"] for j in jobs[:MAX_NAMES]]
    if len(jobs) > MAX_NAMES:
        shown.append(f"and {len(jobs) - MAX_NAMES} more")
    return ", ".join(shown)


def failed(jobs: list[Job]) -> str:
    """Returns the line that names the failed jobs. It names a gate only when no other
    job failed."""
    jobs = [j for j in jobs if j["name"].split(" / ")[-1] not in GATES] or jobs
    return f"Failed job{'s'[: len(jobs) > 1]}: {names(jobs)}." if jobs else ""


def stopped(jobs: list[Job]) -> str:
    """Returns the line that names the stopped agent jobs, or no text."""
    parts = [
        f"Stopped {cause}: {names(held)}."
        for step, cause in STOPS.items()
        if (held := [j for j in jobs if step in j["passed"]])
    ]
    return " ".join([*parts, RERUN]) if parts else ""


def main() -> None:
    path = f"actions/runs/{sys.argv[1]}/jobs?filter=latest&per_page=100"
    jobs = read(gh.api, os.environ["GITHUB_REPOSITORY"], path)
    print(stopped(jobs) or failed(jobs))


if __name__ == "__main__":
    main()
