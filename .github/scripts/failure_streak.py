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

<run> is a file with the JSON of the run attempt, as the REST API gives it. The script
reads the earlier scheduled runs of the same workflow on the same branch. Only runs
that passed or failed count: a cancelled, skipped, or unfinished run is neither.

Each decision uses only facts about the runs, so it does not depend on how far back the
script reads:

- A streak is a series of failed runs with less than QUIET between each two. A pass or
  a gap of QUIET or more ends it.
- Time divides into windows of QUIET, aligned to the UTC epoch. A streak posts at its
  first run when no earlier run in that window failed. Else it posts at its first run
  in the next window, if it lasts that long. So each streak posts at most one time, and
  a workflow posts at most one failure in each window.
- The first pass after a streak that posted posts once, with the count of the failed
  runs since the last pass.

A workflow that runs once a day posts each failure, since each failure starts a streak.
A failure post names the failed jobs.

The digest of triage_failures.py lists the failures of the workflows in DIGESTED, so a
failed run of one posts here only when the digest would leave the run out: when it only
had infra faults, known flakes, or failures that a digest just posted.

When a later attempt of a run decides, the newest earlier attempt that passed or failed
stands just before it. So a later attempt that passes after a failed attempt posts the
recovery, and one that passes after a passed attempt does not post it again. A later
attempt that fails after a failed attempt does not post again. A later attempt posts
nothing when a newer run already decided.
"""

import json
import os
import subprocess
import sys
from collections.abc import Callable
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

import failed_jobs
import gh
import triage_failures

Api = Callable[..., str]

FAILED = frozenset({"failure", "timed_out"})
PASSED = "success"
QUIET = timedelta(hours=6)
PAGE = 100
# Ten pages hold about a week of a workflow that runs each 10 minutes.
PAGES = 10
DIGESTED = frozenset({".github/workflows/nightly.yaml"})


@dataclass(frozen=True)
class Run:
    created: datetime
    conclusion: str

    @property
    def failed(self) -> bool:
        return self.conclusion in FAILED

    @property
    def decided(self) -> bool:
        return self.failed or self.conclusion == PASSED


def parse(run: dict[str, Any]) -> Run:
    return Run(datetime.fromisoformat(run["created_at"]), run.get("conclusion") or "")


def window(t: datetime) -> int:
    return int(t.timestamp() // QUIET.total_seconds())


def window_start(t: datetime) -> datetime:
    return datetime.fromtimestamp(window(t) * QUIET.total_seconds(), UTC)


def streak_start(runs: list[Run], i: int) -> int:
    """Returns the index of the first run of the streak of the failed run i."""
    while (
        i > 0 and runs[i - 1].failed and runs[i].created - runs[i - 1].created < QUIET
    ):
        i -= 1
    return i


def first_in_window(runs: list[Run], i: int) -> bool:
    """Returns True if no run before i in the window of i failed."""
    w = window(runs[i].created)
    j = i - 1
    while j >= 0 and window(runs[j].created) == w:
        if runs[j].failed:
            return False
        j -= 1
    return True


def posts_failure(runs: list[Run], i: int) -> bool:
    """Returns True if the failed run i is the run at which its streak posts."""
    s = streak_start(runs, i)
    if first_in_window(runs, s):
        return i == s
    return window(runs[i].created) != window(runs[s].created) and window(
        runs[i - 1].created
    ) == window(runs[s].created)


def streak_posted(runs: list[Run], i: int) -> bool:
    """Returns True if the streak of the failed run i posted at i or before it."""
    s = streak_start(runs, i)
    return first_in_window(runs, s) or window(runs[i].created) != window(
        runs[s].created
    )


def decide(name: str, url: str, runs: list[Run], complete: bool = True) -> str:
    """Returns the message for the last of runs, which go oldest first, or no text.
    complete is False when the runs may not reach back to the last pass."""
    if not runs or not runs[-1].decided:
        return ""
    runs = [r for r in runs if r.decided]
    i = len(runs) - 1
    if runs[i].failed:
        if posts_failure(runs, i):
            return f"Scheduled run of {name} ended in {runs[i].conclusion}: {url}"
        return ""
    if i == 0 or not runs[i - 1].failed or not streak_posted(runs, i - 1):
        return ""
    failed = i - next((j for j in range(i - 1, -1, -1) if not runs[j].failed), -1) - 1
    count = f"{failed}" if complete or failed < i else f"at least {failed}"
    noun = "run" if failed == 1 else "runs"
    return f"{name} passes again after {count} failed {noun}: {url}"


def enough(runs: list[Run]) -> bool:
    """Returns True if runs, oldest first and ending at the current run, reach back
    past the last pass and the start of the window of the streak after it."""
    body = [r for r in runs[:-1] if r.decided]
    j = len(body)
    while j > 0 and body[j - 1].failed:
        j -= 1
    if j == 0:
        return False
    anchor = body[j].created if j < len(body) else runs[-1].created
    return body[0].created < window_start(anchor)


def listing(api: Api, repo: str, run: dict[str, Any], created: str, page: int) -> Any:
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
        f"created={created}",
        "-F",
        f"per_page={PAGE}",
        "-F",
        f"page={page}",
    )
    return json.loads(out)["workflow_runs"]


def history(
    api: Api, repo: str, run: dict[str, Any], tail: list[Run]
) -> tuple[list[Run], bool]:
    """Returns the earlier runs, oldest first, then tail, and True if the runs reach
    back far enough to decide."""
    runs = tail
    for page in range(1, PAGES + 1):
        listed = listing(api, repo, run, f"<{run['created_at']}", page)
        runs = sorted((parse(r) for r in listed), key=lambda r: r.created) + runs
        if len(listed) < PAGE or enough(runs):
            return runs, True
    return runs, False


def last_decided(api: Api, repo: str, run: dict[str, Any], attempt: int) -> Run | None:
    """Returns the newest attempt before attempt that passed or failed, or None."""
    for n in range(attempt - 1, 0, -1):
        url = f"repos/{repo}/actions/runs/{run['id']}/attempts/{n}"
        prior = Run(parse(run).created, json.loads(api(url)).get("conclusion") or "")
        if prior.decided:
            return prior
    return None


def message(api: Api, repo: str, run: dict[str, Any]) -> str:
    """Returns the message for the run attempt, or no text."""
    current = parse(run)
    if not current.decided:
        return ""
    tail = [current]
    attempt = int(run.get("run_attempt") or 1)
    if attempt > 1:
        newer = listing(api, repo, run, f">{run['created_at']}", 1)
        if any(parse(r).decided for r in newer):
            return ""
        prior = last_decided(api, repo, run, attempt)
        if prior is not None:
            if prior.failed and current.failed:
                return ""
            tail = [prior, current]
    runs, complete = history(api, repo, run, tail)
    return decide(run["name"], run["html_url"], runs, complete)


def digested(api: Api, repo: str, run: dict[str, Any]) -> bool:
    """Returns True if the next digest of triage_failures.py lists a failure of the run.
    It sorts the run as a dry run of that script does, and changes nothing."""
    ended = datetime.fromisoformat(run["updated_at"])
    if ended - parse(run).created >= triage_failures.CREATED:
        # A sweep does not look for a run this old.
        return False
    flakes = Path(__file__).resolve().parents[1] / "flakes.json"
    sweeper = triage_failures.Sweep(
        api=api,
        write=api,
        repo=repo,
        flakes=json.loads(flakes.read_text()),
        dry_run=True,
    )
    # An empty window, so the sweep reads only this run.
    result = triage_failures.sweep(sweeper, ended, ended, {run["id"]: 0})
    triage_failures.repeats(result, triage_failures.posted(api, repo), ended)
    return triage_failures.digest(result, ended, "") is not None


def post(api: Api, repo: str, run: dict[str, Any]) -> str:
    """Returns the text to post for the run attempt, or no text. When a read for the
    digest or the job names fails, the failure still posts."""
    text = message(api, repo, run)
    if not text or not parse(run).failed:
        return text
    if run["path"] in DIGESTED:
        try:
            if digested(api, repo, run):
                return ""
        except subprocess.CalledProcessError as e:
            print(f"Could not sort the run: {e}", file=sys.stderr)
    attempt = int(run.get("run_attempt") or 1)
    path = f"repos/{repo}/actions/runs/{run['id']}/attempts/{attempt}/jobs?per_page=100"
    try:
        jobs = failed_jobs.line(failed_jobs.read(api, path))
    except subprocess.CalledProcessError as e:
        print(f"Could not read the jobs: {e}", file=sys.stderr)
        jobs = ""
    return f"{text}\n{jobs}" if jobs else text


def main(argv: list[str]) -> None:
    run = json.loads(Path(argv[1]).read_text())
    print(post(gh.api, os.environ["GITHUB_REPOSITORY"], run))


if __name__ == "__main__":
    main(sys.argv)
