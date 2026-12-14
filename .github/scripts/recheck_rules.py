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
ran for the child's head. GitHub cannot rerun a job that is still running, so the
script skips it.
Environment: GH_TOKEN, GITHUB_REPOSITORY.
"""

import json
import os
import sys
from collections.abc import Callable
from typing import Any

import gh

WORKFLOW = "relay.pull-request.yaml"
JOB = "Check pull request rules"
RUNS = 20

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
    for run in runs:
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


def recheck(api: Api, write: Api, repo: str, parent: int) -> list[int]:
    """Reruns the completed rules job of each child of parent and returns the numbers
    of the children it reran."""
    ref = api(f"repos/{repo}/pulls/{parent}", "--jq", ".head.ref").strip()
    children = json.loads(
        api(
            f"repos/{repo}/pulls?state=open&base={ref}&per_page=100",
            "--jq",
            "[.[] | {number, sha: .head.sha}]",
        )
    )
    reran = []
    for child in children:
        job = rules_job(api, repo, child["sha"])
        if job is None or job["status"] != "completed":
            print(f"#{child['number']}: no completed rules job to rerun")
            continue
        write(f"repos/{repo}/actions/jobs/{job['id']}/rerun", "-X", "POST")
        print(f"#{child['number']}: reran job {job['id']}")
        reran.append(child["number"])
    return reran


def main() -> None:
    repo = os.environ["GITHUB_REPOSITORY"]
    recheck(gh.api, lambda *a: gh.api(*a, retry=False), repo, int(sys.argv[1]))


if __name__ == "__main__":
    main()
