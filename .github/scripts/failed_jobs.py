#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints the line of a Slack post that names the failed jobs of a run, or no text.

    python3 failed_jobs.py [--stopped] <run ID>

It names at most MAX_NAMES jobs and then counts the rest. It leaves out a job that only
fails because another job failed, unless no other job failed. With --stopped, it names
only the agent jobs that stopped at a usage limit or a rejected login, with how to run
them again. Use that in a report that posts when nothing runs those jobs again.
Environment: GH_TOKEN and GITHUB_REPOSITORY.
"""

import argparse
import json
import os
from collections.abc import Callable
from typing import Any

import gh
from triage_failures import FAILED, GATES

Api = Callable[..., str]
Job = dict[str, Any]

MAX_NAMES = 3
# The step of agent.yaml that takes the seat of a stopped job out of the pool, and what
# stopped the job.
STOPS = {
    "Leave the pool until the usage limit resets": "Stopped at a usage limit",
    "Leave the pool until a person renews the login": (
        "Stopped when Claude rejected the login"
    ),
}
RERUN = "To run the work again, rerun the failed jobs of the run."


def read(api: Api, path: str) -> list[Job]:
    """Returns the jobs at path, a jobs endpoint of the REST API."""
    jq = ".jobs[] | {name, conclusion, steps: [.steps[]? | {name, conclusion}]}"
    out = api(path, "--paginate", "--jq", f"{jq} | tojson")
    return [json.loads(line) for line in out.splitlines() if line]


def names(jobs: list[Job]) -> str:
    """Returns the names of the jobs, at most MAX_NAMES and then a count."""
    shown = [j["name"] for j in jobs[:MAX_NAMES]]
    if len(jobs) > MAX_NAMES:
        shown.append(f"and {len(jobs) - MAX_NAMES} more")
    text = ", ".join(shown)
    return text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def line(jobs: list[Job]) -> str:
    """Returns the line that names the failed jobs, or no text."""
    failed = [j for j in jobs if j["conclusion"] in FAILED]
    causes = [j for j in failed if j["name"].split(" / ")[-1] not in GATES]
    failed = causes or failed
    if not failed:
        return ""
    return f"Failed job{'' if len(failed) == 1 else 's'}: {names(failed)}."


def stopped(jobs: list[Job]) -> str:
    """Returns the line that names the stopped agent jobs, or no text."""
    parts = []
    for step, cause in STOPS.items():
        held = [
            j
            for j in jobs
            if j["conclusion"] in FAILED
            and any(
                s["name"] == step and s["conclusion"] == "success" for s in j["steps"]
            )
        ]
        if held:
            parts.append(f"{cause}: {names(held)}.")
    return " ".join([*parts, RERUN]) if parts else ""


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("run")
    parser.add_argument("--stopped", action="store_true")
    args = parser.parse_args()
    repo = os.environ["GITHUB_REPOSITORY"]
    path = f"repos/{repo}/actions/runs/{args.run}/jobs?filter=latest&per_page=100"
    jobs = read(gh.api, path)
    print(stopped(jobs) if args.stopped else line(jobs))


if __name__ == "__main__":
    main()
