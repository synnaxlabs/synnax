#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints the Slack message for a completed scheduled run, or no text.

    python3 failure_streak.py <run>

<run> is a file with the JSON of the run, as the REST API gives it. The script reads
the earlier scheduled runs of the same workflow on the same branch, oldest first, and
posts only at a change of state:

- A failed run posts when no post for the workflow is younger than QUIET, or when
  the run before it is older than QUIET. Later failures stay silent until a run passes.
- The first run that passes after a failed run that posted posts once, with the count
  of the failed runs since the last pass.

So a workflow that fails and passes in turn posts at most two times in QUIET, and a
workflow that runs once a day posts each failure. A cancelled or skipped run is neither
a pass nor a failure.
"""

import json
import os
import sys
from collections.abc import Callable, Iterable
from dataclasses import dataclass
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any

import gh

Api = Callable[..., str]

FAILED = frozenset({"failure", "timed_out"})
PASSED = "success"
QUIET = timedelta(hours=6)
# One page holds 100 runs: about 17 hours of a workflow that runs each 10 minutes.
HISTORY = 100


@dataclass(frozen=True)
class Run:
    created: datetime
    conclusion: str


def parse(run: dict[str, Any]) -> Run:
    created = datetime.fromisoformat(run["created_at"])
    return Run(created, run.get("conclusion") or "")


def decide(name: str, url: str, runs: Iterable[Run]) -> str:
    """Returns the message for the last of runs, which go oldest first, or no text."""
    announced = False
    failed = 0
    last: datetime | None = None
    previous: datetime | None = None
    text = ""
    for run in runs:
        text = ""
        if run.conclusion in FAILED:
            failed += 1
            quiet = last is None or run.created - last >= QUIET
            spaced = previous is None or run.created - previous >= QUIET
            if spaced or (not announced and quiet):
                announced, last = True, run.created
                text = f"Scheduled run of {name} ended in {run.conclusion}: {url}"
        elif run.conclusion == PASSED:
            if announced:
                last = run.created
                runs_word = "run" if failed == 1 else "runs"
                text = f"{name} passes again after {failed} failed {runs_word}: {url}"
            announced, failed = False, 0
        else:
            continue
        previous = run.created
    return text


def earlier(api: Api, repo: str, run: dict[str, Any]) -> list[Run]:
    """Returns the scheduled runs of the workflow before run, oldest first."""
    path = f"repos/{repo}/actions/workflows/{run['workflow_id']}/runs"
    out = api(
        path,
        "-X",
        "GET",
        "-f",
        "event=schedule",
        "-f",
        f"branch={run['head_branch']}",
        "-f",
        f"created=<{run['created_at']}",
        "-F",
        f"per_page={HISTORY}",
    )
    runs = [parse(r) for r in json.loads(out)["workflow_runs"]]
    return sorted(runs, key=lambda r: r.created)


def message(api: Api, repo: str, run: dict[str, Any]) -> str:
    """Returns the message for run, or no text."""
    runs = [*earlier(api, repo, run), parse(run)]
    return decide(run["name"], run["html_url"], runs)


def main(argv: list[str]) -> None:
    run = json.loads(Path(argv[1]).read_text())
    print(message(gh.api, os.environ["GITHUB_REPOSITORY"], run))


if __name__ == "__main__":
    main(sys.argv)
