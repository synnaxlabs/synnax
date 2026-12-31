#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Sorts the CI jobs that failed since the last sweep and acts on each.

    python3 triage_failures.py --run-id <id> --out <dir> [--dry-run]

It reads the runs that ended between the start of the last successful sweep that was not
a dry run and the start of this one: CI runs in the merge queue, runs of Nightly and
Test - HITL that the schedule or a person started on main, runs of Merge - Auto, and
runs of a push to main. A merge queue run that ends cancelled counts only when a job in
it failed or timed out. A Nightly or Test - HITL run that ends cancelled counts only
when a job in it reached its time limit and no person cancelled it. It sorts each failed
job into one category:

- infra: failure_log.py found a fault of the runner, the disk, the memory, the network,
  a package mirror, a registry, a rate limit, or a timeout. When every failed job of a
  run is infra, it reruns the failed jobs one time: only on the first attempt, only
  while the merge group still exists, and only on the newest run of its branch and
  event. It does not rerun Test - HITL or Merge - Auto: the schedule starts HITL again,
  and a pull request's next change starts Merge - Auto again.
- own: a merge queue job that also failed on the newest CI run of the pull request.
  A job that the pull request's CI does not run, such as Integration, is never own.
  When only the merge groups of one pull request have failed it, in this sweep and in
  the runs its issue links, its note says so.
- known: a test with an open `flake` issue, an open pull request that names its file
  in its title, or a file in `.github/flakes.json`.
- new: all other failures.

It files one issue with the `flake` label for each failed test that is known or new,
except in Test - HITL and Merge - Auto, and comments on that issue when the test fails
again. The issue body holds the test's key, so a test gets one issue. A job that the
issue already links gets no second comment. A job with more than MAX_TESTS failed tests
gets no issues, since one cause such as a lost Core failed them all. A test with no open
issue that failed in a job its pull request's CI does not run gets no issue while one
pull request is in every merge group that failed it, since that change can cause it. A
merge group holds each entry ahead of it in the queue. The summary lists the held test,
and the sweep keeps it in an annotation for the next sweeps, up to HOLD_TTL. A failure
that no held pull request explains files it: a merge group without that pull request, a
push to main, Nightly, or a job that the pull request's CI runs. Reads go through the
retrying gh_api.sh, and each write is sent one time.

Slack posts only when a person should act. From a push to main or Nightly, it posts a
new failure of one test; a new job failure with no single test; and a known flake with
no open issue and no open fix. From Test - HITL and Merge - Auto, it posts each failed
test and each job failure with no single test, and a line of the conductor cases that
passed on their retry. A job failure with no single test there gets one line per error.
A scheduled Test - HITL attempt before the last of its day that found the station's
hardware in use, or server-2 busy, does not post, since both can clear before the next.
From any run, it posts a known flake whose issue reaches RATE failures in RATE_WINDOW
during this sweep. A Nightly, Test - HITL, or Merge - Auto run with only infra faults
that the sweep does not rerun gets one line, one time, and the Test - HITL attempts of
one UTC day share that line. It does not post a failure in the merge queue, since the
queue tells its author, a known flake with an open issue below that rate, any other
infra fault, a job that an earlier successful sweep handled, or a run it could not
read. A failure that a digest posted in the last REPOST, or RUN_REPOST for a whole
Nightly or HITL day, is not posted again. A Merge - Auto failure is a repeat only of
the same pull request. Each line names one test or one job, its first error, its job,
and the open pull request that fixes it. Test lines come first. The jobs of one run
with no single test share a line when they share an error, and all share one line past
MAX_JOB_LINES. When nothing qualifies, it does not post. Each sweep keeps the posted
failures in an annotation for the next.

It writes to <out>:

- slack.json, a Slack payload, only when a failure qualifies for Slack.
- posts.txt, the notice of the posted failures to print when no digest reaches Slack,
  and posts.sent.txt, the notice to print when the digest of slack.json does. A
  failure that a digest cut at MAX_SLACK is not posted.
- issues.json, the issues it filed or commented on. This is the hook for agents: the
  shepherd or the dispatcher can take the open `flake` issues from here.
- summary.md, every failure for the step summary.

A failed request for one run does not stop the others, and that run does not post.
The sweep leaves an annotation that lists it, and the next sweeps read it again, up
to MAX_TRIES sweeps in all. Then the summary lists it as given up. But when only the
rerun request of a failed Nightly still fails in the last of these sweeps, the Nightly
posts as one that got no rerun. --dry-run makes no change on GitHub. Environment:
GH_TOKEN and GITHUB_REPOSITORY.
"""

import argparse
import hashlib
import json
import os
import re
import subprocess
import sys
from collections.abc import Callable
from dataclasses import dataclass, field, replace
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any, Literal

import gh
from failure_log import FailedTest, Verdict, flaky, read

WORKFLOW = "report.ci-failures.yaml"
# The run name of a sweep that is not a dry run.
LIVE = "Sweep"
# The job of the workflow that holds the annotation of the runs a sweep could not read.
SWEEP_JOB = "Sweep failed jobs"
UNREAD = "Unread runs"
# The annotation of the tests that a sweep held, which the next sweep reads.
HELD = "Held tests"
HOLD_TTL = timedelta(days=7)
POSTED = "Posted failures"
MAX_TRIES = 3
REPOST = timedelta(hours=24)
# The posted failures an annotation keeps, so it stays small.
MAX_POSTED = 100
# Workflows of a push to main that are not builds or tests.
IGNORED = ("agent.", "dispatch.", "relay.", "report.", "merge.", "review.", "label.")
HITL = "test.hitl.yaml"
NIGHTLY = "nightly.yaml"
MERGE_AUTO = "merge.auto.yaml"
# The workflows whose every failure on main the digest posts, and that file no issues.
DIGESTED = (HITL, MERGE_AUTO)
# The UTC hour of the last scheduled attempt of Test - HITL in a day.
HITL_LAST_HOUR = 10
# The error of a HITL run that found the station's hardware in use, and the PID and
# user that it gives for each program.
HARDWARE = "These programs use the station's hardware: "
_HOLDER = re.compile(r" \(PID \d+, [^)]*\)")
# The error of a HITL run that found server-2 busy. The load and the held slots follow
# it.
BUSY = "the 1-minute load of server-2 is "
GATES = ("OK", "Wake the shepherd")
FAILED = ("failure", "timed_out")
RUN_FAILED = (*FAILED, "startup_failure")
FIRST_WINDOW = timedelta(minutes=30)
MAX_WINDOW = timedelta(hours=6)
# A run can wait for runners and the groups ahead of it for hours before it ends.
CREATED = timedelta(hours=6)
# A job can wait 24 hours for a runner, and a Nightly has taken 26 hours to end.
NIGHTLY_CREATED = timedelta(hours=48)
# Each source of runs, and how long before the window its runs can start.
SOURCES = (
    ("actions/workflows/ci.yaml/runs?event=merge_group", CREATED),
    ("actions/workflows/nightly.yaml/runs?event=schedule", NIGHTLY_CREATED),
    (
        "actions/workflows/nightly.yaml/runs?event=workflow_dispatch&branch=main",
        NIGHTLY_CREATED,
    ),
    ("actions/runs?event=push&branch=main", CREATED),
    ("actions/workflows/test.hitl.yaml/runs?event=schedule", NIGHTLY_CREATED),
    (
        "actions/workflows/test.hitl.yaml/runs?event=workflow_dispatch&branch=main",
        NIGHTLY_CREATED,
    ),
    (
        "actions/workflows/merge.auto.yaml/runs?event=workflow_dispatch&branch=main",
        CREATED,
    ),
)
# The post of a whole run is kept for as long as a sweep can read the run again.
RUN_REPOST = NIGHTLY_CREATED + MAX_WINDOW
MAX_TESTS = 5
# A known flake whose issue reaches RATE failures in RATE_WINDOW goes to Slack.
RATE = 5
RATE_WINDOW = timedelta(hours=24)
TIMED_OUT = "exceeded the maximum execution time"
# The annotation on each running or queued job of a run that a person cancelled.
CANCELED_BY = "The run was canceled by @"
LABEL = "flake"
MARKER = re.compile(r"<!-- flake-key: (.+?) -->")
# File names too common to tie a pull request title to one test.
GENERIC = {"test", "tests", "spec", "index", "client", "main", "util", "utils", "types"}
MAX_TAIL = 6_000
AGAIN = "Failed again."
# The outcome of a run that the sweep reran.
RERUN = "rerun"
MAX_SLACK = 3_500
# The longest error that one line shows.
MAX_CAUSE = 160
# The most lines that the jobs of one run with no single test get before they share one.
MAX_JOB_LINES = 3
# The job names that one line shows before it counts the rest.
MAX_NAMES = 3
RUN_FIELDS = (
    "{id, name, path, event, status, conclusion, run_attempt, head_branch, head_sha,"
    " created_at, updated_at, html_url, workflow_id, display_title}"
)
_QUEUE = re.compile(r"^gh-readonly-queue/[^/]+/pr-(\d+)-")
_QUEUE_PR = re.compile(r"gh-readonly-queue/[^/]+/pr-(\d+)-")
# The pull request at the end of a squash commit's subject.
_SUBJECT_PR = re.compile(r"\(#(\d+)\)$", re.MULTILINE)

Api = Callable[..., str]
Run = dict[str, Any]
Job = dict[str, Any]
# A held test: the pull requests in each merge group that failed it, and when the sweep
# first held it.
Hold = dict[str, Any]
Category = Literal["infra", "own", "known", "new"]


@dataclass(kw_only=True)
class Failure:
    run: Run
    job: Job
    verdict: Verdict
    category: Category
    # None when the failure is the whole job.
    test: FailedTest | None = None
    note: str = ""
    issue: int | None = None
    # An open pull request that names the test's file as a flake fix.
    fix: int | None = None
    # The pull request of a merge queue run.
    pr: int | None = None
    # The pull request's own CI does not run the job.
    queue_only: bool = False
    # The pull requests in every merge group that failed the test, while it gets no
    # issue.
    blamed: tuple[int, ...] = ()
    # An earlier sweep handled the failure.
    seen: bool = False
    # A person should act, so Slack posts it.
    alert: bool = False
    # The failures in RATE_WINDOW, when they reached RATE in this sweep.
    recent: int = 0
    # The failures since an earlier digest posted this one, while that post is kept,
    # or 0.
    repeat: int = 0

    @property
    def held(self) -> bool:
        return bool(self.blamed)

    def what(self) -> str:
        if self.test:
            return self.test.key()
        return self.verdict.reason

    def group(self) -> str:
        """Returns the key of the failures that share one digest line."""
        if self.test:
            return self.test.key()
        key = f"{self.verdict.reason}: {self.run['name']}: {self.job['name']}"
        if not _digested(self.run):
            return key
        error = self.verdict.error
        # A program gets a new PID when it starts again, and the load of server-2
        # changes between attempts.
        if error.startswith(HARDWARE):
            error = _HOLDER.sub("", error)
        elif BUSY in error:
            error = error[: error.index(BUSY) + len(BUSY)].rstrip()
        return f"{key}: {error}"

    def waits(self) -> bool:
        """Returns True if the failure is of a scheduled HITL attempt before the last
        of its day that found the station's hardware in use or server-2 busy, with no
        failed test. Both can clear before the next attempt."""
        run = self.run
        error = self.verdict.error
        return (
            _workflow(run) == HITL
            and run["event"] == "schedule"
            and not self.verdict.tests
            and (error.startswith(HARDWARE) or BUSY in error)
            and _time(run["created_at"]).hour < HITL_LAST_HOUR
        )


@dataclass(kw_only=True)
class Result:
    failures: list[Failure] = field(default_factory=list)
    # The outcome of the rerun of each run that had only infra failures, by run ID.
    reruns: dict[int, str] = field(default_factory=dict)
    # The runs for which a request failed.
    errors: list[Run] = field(default_factory=list)
    # The sweeps that tried each unread run so far, by run ID, for the next sweep.
    unread: dict[int, int] = field(default_factory=dict)
    # The unread runs that MAX_TRIES sweeps tried.
    given_up: list[Run] = field(default_factory=list)
    # The held tests by key, for the next sweep.
    holds: dict[str, Hold] = field(default_factory=dict)


def _time(text: str) -> datetime:
    return datetime.fromisoformat(text.strip())


def _rows(api: Api, path: str, jq: str) -> list[dict[str, Any]]:
    out = api(path, "--paginate", "--jq", f"{jq} | tojson")
    return [json.loads(line) for line in out.split("\n") if line]


def window(api: Api, repo: str, run_id: int) -> tuple[datetime, datetime]:
    """Returns the start of the last successful sweep that was not a dry run and the
    start of this one. The first sweep looks back FIRST_WINDOW, and no sweep looks back
    past MAX_WINDOW."""
    until = _time(api(f"repos/{repo}/actions/runs/{run_id}", "--jq", ".run_started_at"))
    last = api(
        f"repos/{repo}/actions/workflows/{WORKFLOW}/runs?status=success&per_page=20",
        "--jq",
        f'[.workflow_runs[] | select(.display_title == "{LIVE}")][0].run_started_at'
        " // empty",
    ).strip()
    since = _time(last) if last else until - FIRST_WINDOW
    return max(since, until - MAX_WINDOW), until


def _note(api: Api, repo: str, title: str) -> Any:
    """Returns the JSON of the annotation with title on the job of the last successful
    sweep, or None."""
    last = api(
        f"repos/{repo}/actions/workflows/{WORKFLOW}/runs?status=success&per_page=20",
        "--jq",
        f'[.workflow_runs[] | select(.display_title == "{LIVE}")][0].id // empty',
    ).strip()
    if not last:
        return None
    jobs = api(
        f"repos/{repo}/actions/runs/{last}/jobs?per_page=100",
        *("--jq", f'.jobs[] | select(.name == "{SWEEP_JOB}") | .id'),
    ).split()
    for job_id in jobs:
        out = api(
            f"repos/{repo}/check-runs/{job_id}/annotations?per_page=100",
            *("--paginate", "--jq", f'.[] | select(.title == "{title}") | .message'),
        ).strip()
        if out:
            return json.loads(out.splitlines()[0])
    return None


def unread(api: Api, repo: str) -> dict[int, int]:
    """Returns the runs that the last successful sweep could not read, with the number
    of sweeps that tried each, from the annotation of its job."""
    tries = _note(api, repo, UNREAD) or {}
    return {int(k): int(v) for k, v in tries.items()}


def holds(api: Api, repo: str) -> dict[str, Hold]:
    """Returns the tests that the last successful sweep held, from the annotation of
    its job."""
    held: dict[str, Hold] = _note(api, repo, HELD) or {}
    return held


def posted(api: Api, repo: str) -> dict[str, dict[str, Any]]:
    """Returns the failures that digests posted, as the last successful sweep kept
    them: by the key that _key returns, the time of the post and the failures since."""
    return _note(api, repo, POSTED) or {}


def _key(failure: Failure) -> str:
    """Returns the key of the post of failure. The infra faults of a run share one, and
    those of the HITL attempts of one UTC day share one, since each attempt is a new
    run. Each run of Merge - Auto is for its own pull request, so its key holds the run
    name."""
    run = failure.run
    if failure.category == "infra":
        if _workflow(run) == HITL:
            return f"day {HITL} {_time(run['created_at']).date()}"
        return f"run {run['id']}"
    group = failure.group()
    if _workflow(run) == MERGE_AUTO:
        group += f": {run['display_title']}"
    return hashlib.sha256(group.encode()).hexdigest()[:16]


def _kept(key: str) -> timedelta:
    return RUN_REPOST if key.startswith(("run ", "day ")) else REPOST


def repeats(
    result: Result, before: dict[str, dict[str, Any]], until: datetime
) -> dict[str, dict[str, Any]]:
    """Marks each failure to post that a digest posted in the REPOST before until, or
    the RUN_REPOST for a whole run, with its failures since that post. Returns the posts
    for the next sweep when this sweep posts nothing."""
    after = {k: v for k, v in before.items() if _time(v["at"]) > until - _kept(k)}
    groups: dict[str, list[Failure]] = {}
    for f in result.failures:
        if f.alert:
            groups.setdefault(_key(f), []).append(f)
    for key, group in groups.items():
        if key not in after:
            continue
        after[key] = {**after[key], "n": after[key]["n"] + len(group)}
        for f in group:
            f.repeat = after[key]["n"]
    return after


def record(
    posts: dict[str, dict[str, Any]], sent: dict[str, int], until: datetime
) -> dict[str, dict[str, Any]]:
    """Returns posts with the groups of sent, which a digest posted at until. It keeps
    each group of sent, and the newest earlier posts up to MAX_POSTED in all."""
    room = max(0, MAX_POSTED - len(sent))
    older = sorted(
        ((k, v) for k, v in posts.items() if k not in sent), key=lambda kv: kv[1]["at"]
    )
    kept = dict(older[max(0, len(older) - room) :])
    for key, n in sent.items():
        kept[key] = {"at": until.isoformat(), "n": n}
    return kept


def _unread(run: Run, job: Job, since: datetime | None) -> bool:
    """Returns True unless job is of an earlier attempt of run and ended before
    since."""
    attempt = run["run_attempt"]
    if since is None or (job.get("run_attempt") or attempt) >= attempt:
        return True
    return bool(job.get("completed_at")) and _time(job["completed_at"]) >= since


def watched(run: Run, since: datetime, until: datetime) -> bool:
    """Returns True if run ended in the window with a conclusion worth a look. A run
    ends cancelled when a job reaches its time limit, and only the annotations of its
    jobs tell that from a run that a person cancelled."""
    name = _workflow(run)
    return (
        run["status"] == "completed"
        and since <= _time(run["updated_at"]) < until
        and (
            run["conclusion"] in RUN_FAILED
            or (run["event"] == "merge_group" and run["conclusion"] == "cancelled")
            or _cut(run)
        )
        and (name in DIGESTED or not name.startswith(IGNORED))
    )


def _workflow(run: Run) -> str:
    """Returns the file name of the workflow of run."""
    return str(run["path"].split("/")[-1])


def _digested(run: Run) -> bool:
    """Returns True if run is of a workflow in DIGESTED, on main."""
    return _workflow(run) in DIGESTED and run["head_branch"] == "main"


def _nightly(run: Run) -> bool:
    """Returns True if run is a scheduled Nightly, or a Nightly that a person started
    on main."""
    return bool(
        run["event"] == "schedule"
        or (
            run["event"] == "workflow_dispatch"
            and _workflow(run) == NIGHTLY
            and run["head_branch"] == "main"
        )
    )


def _reported(run: Run) -> bool:
    """Returns True if Slack posts the failures of run one by one."""
    return run["event"] == "push" or _nightly(run) or _digested(run)


def _posts_infra(run: Run) -> bool:
    """Returns True if Slack posts the infra faults of run when it gets no rerun: run is
    a Nightly, or a run of a workflow in DIGESTED, that ended. An unread run can be in
    progress again. A cancelled run has faults only when a job reached its time
    limit."""
    return (
        (_nightly(run) or _digested(run))
        and run["status"] == "completed"
        and (run["conclusion"] in FAILED or _cut(run))
    )


def names(jobs: list[Job]) -> str:
    """Returns the names of at most MAX_NAMES jobs, and the count of the rest."""
    shown = [j["name"] for j in jobs[:MAX_NAMES]]
    if len(jobs) > MAX_NAMES:
        shown.append(f"and {len(jobs) - MAX_NAMES} more")
    return ", ".join(shown)


def _cut(run: Run) -> bool:
    """Returns True if run is a Nightly or a Test - HITL run on main that ended
    cancelled, so a job time limit or a person ended it."""
    return bool(
        run["conclusion"] == "cancelled"
        and _workflow(run) in (NIGHTLY, HITL)
        and run["head_branch"] == "main"
    )


def failed_jobs(run: Run, jobs: list[Job], since: datetime | None = None) -> list[Job]:
    """Returns the jobs of run that failed. A job that reached its timeout ends
    cancelled with a runner. In the merge queue, the runner fleet controller cancels
    every job of a run when one fails or is cancelled, so a run with no failed job
    returns the cancelled job that ended first. In any run that ended cancelled, the
    caller checks the cancelled jobs for a timeout. When since is given, a job of an
    earlier attempt that ended before since is left out, since the sweep of that window
    read it."""
    jobs = [
        j
        for j in jobs
        if j["name"].split(" / ")[-1] not in GATES and _unread(run, j, since)
    ]
    if run["event"] == "merge_group":
        out = [j for j in jobs if j["conclusion"] in FAILED]
        cancelled = [
            j for j in jobs if j["conclusion"] == "cancelled" and j.get("runner_id")
        ]
        if out or not cancelled:
            return out
        return [min(cancelled, key=lambda j: j.get("completed_at") or "")]
    return [
        j
        for j in jobs
        if j["conclusion"] in FAILED
        or (
            j["conclusion"] == "cancelled"
            and bool(j.get("runner_id"))
            and (run["conclusion"] != "cancelled" or _cut(run))
        )
    ]


def _mentions(title: str, test: FailedTest) -> bool:
    stem = test.file.split("/")[-1].split(".")[0]
    if len(stem) < 4 or stem.lower() in GENERIC:
        return False
    return re.search(rf"(?<![\w.]){re.escape(stem)}(?!\w)", title) is not None


class Sweep:
    """Holds what one sweep has read, so it reads each item from GitHub one time.
    api sends reads through the retrying gh_api.sh, and write sends each write one
    time, since a write that failed can still have landed."""

    def __init__(
        self,
        *,
        api: Api,
        write: Api,
        repo: str,
        flakes: list[dict[str, Any]],
        dry_run: bool,
    ) -> None:
        self.api = api
        self.write = write
        self.repo = repo
        self.flakes = flakes
        self.dry_run = dry_run
        # For each pull request, its newest CI run's job names and failed job names.
        self._pr_jobs: dict[int, tuple[set[str], set[str]]] = {}
        self._issues: dict[str, int] | None = None
        # The text of each issue and its comments, which holds the jobs it names.
        self._issue_text: dict[int, str] = {}
        # The issues whose comments are in _issue_text.
        self._read: set[int] = set()
        # The failures each issue recorded, as the time and the text: its body, and
        # each comment of a later failure.
        self._records: dict[int, list[tuple[datetime, str]]] = {}
        self._bodies: dict[int, str] = {}
        self._fix_prs: list[dict[str, Any]] | None = None
        # The pull requests in the merge group of each head commit.
        self._group_prs: dict[str, set[int]] = {}
        # The keys of the issues this sweep filed, which make no test known.
        self.filed: set[str] = set()
        self.touched: list[dict[str, Any]] = []

    def runs(self, since: datetime, until: datetime) -> list[Run]:
        jq = f".workflow_runs[] | {RUN_FIELDS}"
        runs = []
        for source, age in SOURCES:
            created = (since - age).strftime("%Y-%m-%dT%H:%M:%SZ")
            path = f"repos/{self.repo}/{source}&created=>={created}&per_page=100"
            runs += [r for r in _rows(self.api, path, jq) if watched(r, since, until)]
        return runs

    def run(self, run_id: int) -> Run:
        [run] = _rows(self.api, f"repos/{self.repo}/actions/runs/{run_id}", RUN_FIELDS)
        return run

    def jobs(self, run_id: int) -> list[Job]:
        return _rows(
            self.api,
            f"repos/{self.repo}/actions/runs/{run_id}/jobs?filter=latest&per_page=100",
            ".jobs[] | {id, name, conclusion, runner_id, html_url, completed_at,"
            " run_attempt}",
        )

    def annotations(self, job: Job, *, required: bool = False) -> str:
        """Returns the annotation messages of job. When the read fails, it returns no
        text, or raises if required."""
        try:
            return self.api(
                f"repos/{self.repo}/check-runs/{job['id']}/annotations?per_page=100",
                *("--paginate", "--jq", ".[].message"),
            )
        except subprocess.CalledProcessError:
            if required:
                raise
            return ""

    def _person_cancelled(self, jobs: list[Job], read: set[int]) -> bool:
        """Returns True if a person cancelled one of jobs that is not in read, such as
        a job that still waited for a runner. It stops at the first one."""
        return any(
            CANCELED_BY in self.annotations(j, required=True)
            for j in jobs
            if j["conclusion"] == "cancelled" and j["id"] not in read
        )

    def verdict(self, job: Job, annotations: str) -> Verdict:
        try:
            log = self.api(
                f"repos/{self.repo}/actions/jobs/{job['id']}/logs",
                "--allow-escape-sequences",
            )
        except subprocess.CalledProcessError:
            # GitHub keeps no log for a job whose runner was lost.
            log = ""
        return read(log, annotations)

    def pr_jobs(self, pr: int) -> tuple[set[str], set[str]]:
        """Returns the job names and the failed job names of the newest CI run of the
        head of pr."""
        if pr not in self._pr_jobs:
            sha = self.api(f"repos/{self.repo}/pulls/{pr}", "--jq", ".head.sha")
            newest = self.api(
                f"repos/{self.repo}/actions/workflows/ci.yaml/runs?head_sha="
                f"{sha.strip()}&event=pull_request&per_page=1",
                *("--jq", ".workflow_runs[0].id // empty"),
            ).strip()
            jobs = self.jobs(int(newest)) if newest else []
            self._pr_jobs[pr] = (
                {j["name"] for j in jobs},
                {j["name"] for j in jobs if j["conclusion"] in FAILED},
            )
        return self._pr_jobs[pr]

    def issues(self) -> dict[str, int]:
        """Returns the open flake issues by test key."""
        if self._issues is None:
            rows = _rows(
                self.api,
                f"repos/{self.repo}/issues?labels={LABEL}&state=open&per_page=100",
                ".[] | select(.pull_request | not) | {number, body, created_at}",
            )
            self._issues = {}
            for row in rows:
                match = MARKER.search(row["body"] or "")
                if match:
                    self._issues[match.group(1)] = row["number"]
                    self._issue_text[row["number"]] = row["body"]
                    self._bodies[row["number"]] = row["body"]
                    if row.get("created_at"):
                        opened = _time(row["created_at"])
                        self._records[row["number"]] = [(opened, row["body"])]
        return self._issues

    def _names(self, number: int, url: str) -> bool:
        """Returns True if issue number or one of its comments links url."""
        if number not in self._read:
            comments = _rows(
                self.api,
                f"repos/{self.repo}/issues/{number}/comments?per_page=100",
                ".[] | {created_at, body}",
            )
            for c in comments:
                body = c["body"] or ""
                self._issue_text[number] = self._issue_text.get(number, "") + body
                if body.startswith(AGAIN):
                    records = self._records.setdefault(number, [])
                    records.append((_time(c["created_at"]), body))
            self._read.add(number)
        return _links(self._issue_text[number], url)

    def issue_prs(self, key: str) -> set[int]:
        """Returns the pull requests of the merge groups that the issue of key links."""
        number = self.issues().get(key)
        if number is None:
            return set()
        if number:
            self._names(number, "")
        return {int(n) for n in _QUEUE_PR.findall(self._issue_text.get(number, ""))}

    def rate(self, key: str, since: datetime, jobs: set[str]) -> int:
        """Returns how many failures the open issue of key recorded since since, not
        counting the records that link one of jobs."""
        number = self.issues().get(key)
        if not number:
            return 0
        self._names(number, "")
        return sum(
            1
            for t, text in self._records.get(number, [])
            if t >= since and not any(_links(text, j) for j in jobs)
        )

    def opened_for(self, key: str, jobs: set[str]) -> bool:
        """Returns True if the issue of key opened for one of jobs: this sweep filed it,
        or a sweep that failed before its Slack post did."""
        if key in self.filed:
            return True
        body = self._bodies.get(self.issues().get(key) or 0, "")
        return any(_links(body, j) for j in jobs)

    def group_prs(self, failure: Failure) -> set[int]:
        """Returns the pull requests in the merge group of failure: its own, and each
        entry ahead of it in the queue that main does not hold. When the read fails, it
        returns only its own."""
        sha = failure.run["head_sha"]
        if sha not in self._group_prs:
            try:
                out = self.api(
                    f"repos/{self.repo}/compare/main...{sha}",
                    *("--jq", '.commits[].commit.message | split("\\n")[0]'),
                )
                prs = {int(n) for n in _SUBJECT_PR.findall(out)}
            except subprocess.CalledProcessError as e:
                print(f"Merge group {sha}: {e}", file=sys.stderr)
                prs = set()
            self._group_prs[sha] = prs
        return self._group_prs[sha] | {failure.pr or 0}

    def fix_pr(self, test: FailedTest) -> int | None:
        """Returns an open pull request whose title names a flake and, as a whole word,
        the name of the test file."""
        if self._fix_prs is None:
            self._fix_prs = _rows(
                self.api,
                "search/issues?q="
                + f"repo:{self.repo}+is:pr+is:open+in:title+flake&per_page=100",
                ".items[] | {number, title}",
            )
        return next(
            (p["number"] for p in self._fix_prs if _mentions(p["title"], test)), None
        )

    def known(self, test: FailedTest) -> str | None:
        """Returns why test is a known flake, or None."""
        notes = []
        if test.key() in self.issues() and test.key() not in self.filed:
            notes.append(f"issue #{self.issues()[test.key()]}")
        pr = self.fix_pr(test)
        if pr:
            notes.append(f"fix open in #{pr}")
        entry = flaky(test, self.flakes)
        if entry:
            fixes = ", ".join(f"#{n}" for n in entry["fixes"])
            notes.append(f"fixed {len(entry['fixes'])} times before ({fixes})")
        return "; ".join(notes) or None

    def file(self, failure: Failure) -> None:
        """Files an issue for the failed test, or comments on its open issue. A job
        that the issue already links was handled by an earlier sweep, so it is marked
        seen and gets no comment."""
        assert failure.test
        key = failure.test.key()
        url = failure.job["html_url"]
        error = failure.verdict.errors.get(key)
        # The error is at the start of its block and the tail's is at the end.
        tail = error[:MAX_TAIL] if error else failure.verdict.tail[-MAX_TAIL:]
        where = (
            f"- Job: [{failure.job['name']}]({url})\n"
            f"- Run: [{failure.run['name']}: {failure.run['display_title']}]"
            f"({failure.run['html_url']}), `{failure.run['event']}` on "
            f"`{failure.run['head_branch']}`\n"
        )
        title = "Error" if error else "Log tail"
        log = f"<details><summary>{title}</summary>\n\n````text\n{tail}\n````\n\n"
        log += "</details>\n"
        if key in self.issues():
            number = self.issues()[key]
            failure.issue = number or None
            if number and self._names(number, url):
                failure.seen = True
                return
            body = f"{AGAIN}\n\n{where}\n{log}"
            if not self.dry_run:
                self.write(
                    f"repos/{self.repo}/issues/{number}/comments",
                    *("-X", "POST", "-f", f"body={body}"),
                )
            self._issue_text[number] = self._issue_text.get(number, "") + body
            self.touched.append({"number": number, "key": key, "new": False})
            return
        known = f"\nKnown before: {failure.note}.\n" if failure.note else ""
        body = (
            f"<!-- flake-key: {key} -->\n`{key}` failed in CI.\n\n{where}{known}\n"
            f"{log}\nTo fix it: reproduce the failure, find the cause, and fix it "
            "there. The CI failure sweep comments here each time the test fails "
            "again.\n"
        )
        number = 0
        if not self.dry_run:
            out = self.write(
                f"repos/{self.repo}/issues",
                *("-X", "POST", "-f", f"title=Flaky test: {key}"[:256]),
                *("-f", f"body={body}", "-f", f"labels[]={LABEL}"),
                *("--jq", ".number"),
            )
            number = int(out)
        self.issues()[key] = number
        self._issue_text[number] = body
        self._read.add(number)
        self.filed.add(key)
        self.touched.append({"number": number, "key": key, "new": True})
        failure.issue = number or None

    def rerun(self, run: Run) -> str:
        """Reruns the failed jobs of run if it is safe and returns the outcome."""
        if _workflow(run) in DIGESTED:
            return "not rerun: the sweep does not rerun this workflow"
        if run["run_attempt"] != 1:
            return "not rerun: it was rerun before"
        if run["event"] == "merge_group":
            try:
                self.api(f"repos/{self.repo}/git/ref/heads/{run['head_branch']}")
            except subprocess.CalledProcessError:
                match = _QUEUE.match(run["head_branch"] or "")
                pr = f" #{match.group(1)}" if match else ""
                return f"not rerun: the group left the queue; requeue{pr} if it left"
        else:
            newest = self.api(
                f"repos/{self.repo}/actions/workflows/{run['workflow_id']}/runs?"
                f"branch={run['head_branch']}&event={run['event']}&per_page=1",
                *("--jq", ".workflow_runs[0].id"),
            ).strip()
            if newest != str(run["id"]):
                return "not rerun: a newer run exists"
        if not self.dry_run:
            path = f"repos/{self.repo}/actions/runs/{run['id']}/rerun-failed-jobs"
            self.write(path, "-X", "POST")
        return RERUN

    def sort(self, run: Run, since: datetime | None = None) -> list[Failure]:
        """Sorts the failed jobs of run. It reads only, so a sweep can sort every run
        before it acts."""
        if run["conclusion"] == "startup_failure":
            job = {"id": 0, "name": run["name"], "html_url": run["html_url"]}
            verdict = Verdict(
                kind="unknown",
                reason="startup failure",
                tests=(),
                tail="",
                error="startup failure",
            )
            return [Failure(run=run, job=job, verdict=verdict, category="new")]
        match = _QUEUE.match(run["head_branch"] or "")
        pr = int(match.group(1)) if match else None
        out: list[Failure] = []
        cut = _cut(run)
        latest = self.jobs(run["id"])
        jobs = [
            (j, self.annotations(j, required=cut))
            for j in failed_jobs(run, latest, since)
        ]
        if cut and (
            not any(TIMED_OUT in notes for _, notes in jobs)
            or any(CANCELED_BY in notes for _, notes in jobs)
            or self._person_cancelled(latest, {j["id"] for j, _ in jobs})
        ):
            return []
        for job, annotations in jobs:
            # A cancelled job of the merge queue or of a cancelled run counts only when
            # it timed out. Each job that a run cancels logs that the operation was
            # canceled, so only GitHub's timeout annotation tells.
            if (
                job["conclusion"] == "cancelled"
                and (cut or run["event"] == "merge_group")
                and TIMED_OUT not in annotations
            ):
                continue
            verdict = self.verdict(job, annotations)
            if verdict.kind == "collateral":
                continue
            failure = Failure(run=run, job=job, verdict=verdict, category="new", pr=pr)
            if verdict.kind == "infra":
                failure.category = "infra"
            elif pr:
                names, failed = self.pr_jobs(pr)
                if job["name"] in failed:
                    failure.category = "own"
                    failure.note = f"also failed on #{pr}"
                failure.queue_only = job["name"] not in names
            if (
                failure.category != "new"
                or not verdict.tests
                or len(verdict.tests) > MAX_TESTS
            ):
                if failure.category == "new" and verdict.tests:
                    failure.note = f"{len(verdict.tests)} tests failed"
                out.append(failure)
                continue
            out += [replace(failure, test=test) for test in verdict.tests]
        return out


def _queue_only(failures: list[Failure], sweeper: Sweep) -> None:
    """Notes a failure of a job that the pull request's CI never runs when only the
    merge groups of one pull request have failed it. It counts the pull requests of
    this sweep and of the merge groups that the test's issue links, so the count
    reaches past one sweep."""
    queue_only = [
        f for f in failures if f.queue_only and f.pr and f.category in ("new", "known")
    ]
    prs: dict[str, set[int]] = {}
    for f in queue_only:
        prs.setdefault(f.group(), set()).add(f.pr or 0)
    for f in queue_only:
        if f.held:
            blamed = ", ".join(f"#{n}" for n in f.blamed)
            note = f"no issue yet: each merge group that failed it holds {blamed}, and"
            note += " its CI does not run this job"
        elif f.test and f.test.key() in sweeper.filed:
            continue
        else:
            seen = set(prs[f.group()])
            if f.test:
                seen |= sweeper.issue_prs(f.test.key())
            if len(seen) > 1:
                continue
            note = f"only #{f.pr}'s merge groups failed it so far, and its CI does not"
            note += " run this job"
        f.note = f"{f.note}; {note}" if f.note else note


def _hold(
    failures: list[Failure], sweeper: Sweep, held: dict[str, Hold], until: datetime
) -> dict[str, Hold]:
    """Holds the issue of each test with no open issue that failed in a job its pull
    request's CI does not run, while a pull request is in every merge group that failed
    it: in this sweep and in the sweeps that held it before. Returns the holds for the
    next sweep."""
    out = {
        key: hold
        for key, hold in held.items()
        if key not in sweeper.issues() and until - _time(hold["since"]) < HOLD_TTL
    }
    tests: dict[str, list[Failure]] = {}
    for f in failures:
        if f.test:
            tests.setdefault(f.group(), []).append(f)
    for key, group in tests.items():
        if key in sweeper.issues() or not any(f.queue_only and f.pr for f in group):
            continue
        blamed = set(out[key]["prs"]) if key in out else None
        for f in group:
            prs = sweeper.group_prs(f) if f.queue_only and f.pr else set()
            blamed = prs if blamed is None else blamed & prs
        for f in group:
            f.blamed = tuple(sorted(blamed or ()))
        if blamed:
            since = out[key]["since"] if key in out else until.isoformat()
            out[key] = {"prs": sorted(blamed), "since": since}
        else:
            out.pop(key, None)
    return out


def sweep(
    sweeper: Sweep,
    since: datetime,
    until: datetime,
    unread: dict[int, int] | None = None,
    held: dict[str, Hold] | None = None,
) -> Result:
    """Sorts the runs that ended in the window and the runs in unread, then acts on
    them. A failed request for one run does not stop the other runs. The result keeps
    that run for the next sweep, until MAX_TRIES sweeps have tried it. held holds the
    tests that earlier sweeps held."""
    unread = unread or {}
    result = Result()
    to_read = sweeper.runs(since, until)
    ids = {r["id"] for r in to_read}
    for run_id in sorted(set(unread) - ids):
        try:
            to_read.append(sweeper.run(run_id))
        except subprocess.CalledProcessError as e:
            print(f"Run {run_id}: {e}", file=sys.stderr)
            url = f"https://github.com/{sweeper.repo}/actions/runs/{run_id}"
            result.errors.append({"id": run_id, "name": "Run", "html_url": url})
    for run in to_read:
        try:
            start = None if run["id"] in unread else since
            result.failures += sweeper.sort(run, start)
        except subprocess.CalledProcessError as e:
            print(f"Run {run['id']}: {e}", file=sys.stderr)
            result.errors.append(run)
    result.holds = _hold(result.failures, sweeper, held or {}, until)
    runs: dict[int, list[Failure]] = {}
    for f in result.failures:
        runs.setdefault(f.run["id"], []).append(f)
    for failures in runs.values():
        run = failures[0].run
        try:
            for f in failures:
                if f.test and f.category in ("new", "known"):
                    note = sweeper.known(f.test)
                    f.fix = sweeper.fix_pr(f.test)
                    f.category, f.note = ("known", note) if note else ("new", "")
                    if not f.held and not _digested(run):
                        sweeper.file(f)
            if all(f.category == "infra" for f in failures):
                last = unread.get(run["id"], 0) + 1 >= MAX_TRIES
                try:
                    outcome = sweeper.rerun(run)
                except subprocess.CalledProcessError:
                    if not (last and _posts_infra(run)):
                        raise
                    outcome = "not rerun: the request failed"
                result.reruns[run["id"]] = outcome
                if outcome != RERUN and _posts_infra(run):
                    for f in failures:
                        f.alert = True
        except subprocess.CalledProcessError as e:
            print(f"Run {run['id']}: {e}", file=sys.stderr)
            result.errors.append(run)
    errored = {r["id"] for r in result.errors}
    result.failures = [f for f in result.failures if f.run["id"] not in errored]
    _queue_only(result.failures, sweeper)
    _alert(result.failures, sweeper, until)
    for run in {r["id"]: r for r in result.errors}.values():
        tries = unread.get(run["id"], 0) + 1
        if tries < MAX_TRIES:
            result.unread[run["id"]] = tries
        else:
            result.given_up.append(run)
    return result


def _alert(failures: list[Failure], sweeper: Sweep, until: datetime) -> None:
    """Marks the failures that a person should act on, which Slack posts. An issue or
    comment that links a job of this sweep came from this sweep, or from a sweep that
    failed before its Slack post, so it counts as this sweep's own."""
    fresh: dict[str, int] = {}
    jobs: dict[str, set[str]] = {}
    for f in failures:
        if f.test and f.category == "known":
            fresh[f.group()] = fresh.get(f.group(), 0) + 1
            jobs.setdefault(f.group(), set()).add(f.job["html_url"])
    for f in failures:
        if f.category not in ("new", "known") or f.held:
            continue
        reported = _reported(f.run)
        if f.category == "new" or _digested(f.run):
            f.alert = reported and not f.waits()
            continue
        if not f.test:
            continue
        key = f.test.key()
        if sweeper.opened_for(key, jobs[key]):
            f.alert = reported and sweeper.fix_pr(f.test) is None
            continue
        before = sweeper.rate(key, until - RATE_WINDOW, jobs[key])
        after = before + fresh[key]
        if before < RATE <= after:
            f.alert = True
            f.recent = after
            hours = int(RATE_WINDOW.total_seconds() // 3600)
            f.note += f"; failed {after} times in {hours} hours"


def _links(text: str, url: str) -> bool:
    """Returns True if the Markdown text links url."""
    return f"({url})" in text


def _slack(text: str) -> str:
    return text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def _cause(failure: Failure) -> str:
    """Returns the first error of failure on one line, at most MAX_CAUSE long."""
    verdict = failure.verdict
    if failure.test:
        text = verdict.causes.get(failure.test.key(), "")
    elif verdict.tests:
        text = f"{len(verdict.tests)} tests failed, first {verdict.tests[0].key()}"
    else:
        text = verdict.error
    text = " ".join(text.replace("`", "'").split())
    return text[: MAX_CAUSE - 1] + "…" if len(text) > MAX_CAUSE else text


def _title(runs: list[Run]) -> str:
    """Returns the name of runs. A workflow in DIGESTED shows each run name, such as
    the pull request of a Merge - Auto run."""
    if not _digested(runs[0]):
        return str(runs[0]["name"])
    return ", ".join(dict.fromkeys(r["display_title"] for r in runs))


def _line(group: list[Failure], repo_url: str) -> str:
    """Returns one line for the failures of one test, of one job, of the jobs of one
    run that _groups folds, or of the infra faults of one run."""
    first = group[0]
    if first.category == "infra":
        run = first.run
        cause = "still has only infrastructure faults after its rerun"
        if run["run_attempt"] == 1:
            cause = "has only infrastructure faults and got no rerun"
        jobs = _slack(names([f.job for f in group]))
        title = _title([run])
        return f"• `{_slack(title)}` {cause}: {jobs}, <{run['html_url']}|run>"
    failed = list({f.group(): f.job for f in group}.values())
    if len(failed) > 1:
        run = first.run
        causes = {_cause(f) for f in group}
        line = (
            f"• `{_slack(_title([run]))}`: {len(failed)} jobs failed: "
            f"{_slack(names(failed))}, <{run['html_url']}|run>"
        )
        cause = causes.pop() if len(causes) == 1 else ""
        return f"{line}. Error: `{_slack(cause)}`" if cause else line
    if first.test:
        name = first.test.key()
    elif first.job["name"] == first.run["name"]:
        name = first.job["name"]
    else:
        name = f"{_title([f.run for f in group])} / {first.job['name']}"
    n = first.recent or len(group)
    count = f"{n} failure{'' if n == 1 else 's'}"
    if first.recent:
        count += f" in {int(RATE_WINDOW.total_seconds() // 3600)} hours"
    line = f"• `{_slack(name)}`: {count}, <{first.job['html_url']}|job>"
    if first.fix:
        line += f", fix open in <{repo_url}/pull/{first.fix}|#{first.fix}>"
    cause = _cause(first)
    return f"{line}. Error: `{_slack(cause)}`" if cause else line


def _retried(failure: Failure) -> str:
    """Returns the line of the conductor cases of the job of failure that passed on
    their retry, for a run of a workflow in DIGESTED, or an empty string."""
    tests = failure.verdict.retried
    if not tests or not _digested(failure.run):
        return ""
    names = ", ".join(f"`{_slack(t.key())}`" for t in tests)
    job = _slack(f"{failure.run['name']} / {failure.job['name']}")
    return f"• `{job}` passed on retry: {names}"


def _groups(shown: list[Failure]) -> list[list[Failure]]:
    """Returns the failures of each digest line, tests first: one test, one job, the
    jobs of one run with no single test that share an error or pass MAX_JOB_LINES, or
    the infra faults of one run."""
    groups: dict[str, list[Failure]] = {}
    for f in shown:
        key = f"run {f.run['id']}" if f.category == "infra" else f.group()
        groups.setdefault(key, []).append(f)
    tests = [g for g in groups.values() if g[0].test]
    infra = [g for g in groups.values() if g[0].category == "infra"]
    runs: dict[int, list[list[Failure]]] = {}
    for g in groups.values():
        if not g[0].test and g[0].category != "infra":
            runs.setdefault(g[0].run["id"], []).append(g)
    jobs: list[list[Failure]] = []
    for run in runs.values():
        same: dict[str, list[Failure]] = {}
        for g in run:
            same.setdefault(_cause(g[0]) or g[0].group(), []).extend(g)
        lines = list(same.values())
        jobs += [[f for g in run for f in g]] if len(lines) > MAX_JOB_LINES else lines
    return tests + jobs + infra


@dataclass(kw_only=True)
class Digest:
    text: str
    # The failures of each post that text makes for the first time, by the key that
    # _key returns.
    sent: dict[str, int]


def digest(result: Result, repo_url: str) -> Digest | None:
    """Returns the Slack text of the failures that a person should act on and that no
    earlier digest posted, while that post is kept, or None when there are none."""
    shown = [f for f in result.failures if f.alert and not f.repeat]
    if not shown:
        return None
    lines: list[tuple[str, list[Failure]]] = [("*CI failures*", [])]
    groups = _groups(shown)
    # The line of a job's retried cases follows the last line of that job.
    last = {f.job["html_url"]: i for i, g in enumerate(groups) for f in g}
    for i, g in enumerate(groups):
        lines.append((_line(g, repo_url), g))
        ends = {f.job["html_url"]: f for f in g if last[f.job["html_url"]] == i}
        lines += [(r, []) for r in map(_retried, ends.values()) if r]
    size = len(lines[0][0])
    end = 1
    while end < len(lines) and size + 1 + len(lines[end][0]) <= MAX_SLACK:
        size += 1 + len(lines[end][0])
        end += 1
    text = "\n".join(line for line, _ in lines[:end])
    if end < len(lines):
        text += "\n… more in the run summary."
    sent: dict[str, int] = {}
    for _, g in lines[:end]:
        for f in g:
            key = _key(f)
            sent[key] = f.recent or sent.get(key, 0) + 1
    return Digest(text=text, sent=sent)


def summary(result: Result) -> str:
    if not result.failures and not result.errors:
        return "No failed jobs.\n"
    rows = ["| Category | Job | Failure | Note |", "|---|---|---|---|"]
    for f in result.failures:
        note = f.note or result.reruns.get(f.run["id"], "")
        if f.seen:
            note = f"{note} (handled before)".strip()
        cell = f.what().replace("|", "\\|")
        rows.append(
            f"| {f.category} | [{f.job['name']}]({f.job['html_url']}) | `{cell}` |"
            f" {note} |"
        )
    given_up = {r["id"] for r in result.given_up}
    for r in {r["id"]: r for r in result.errors}.values():
        if r["id"] in given_up:
            note = f"given up after {MAX_TRIES} sweeps"
        else:
            note = f"try {result.unread[r['id']]} of {MAX_TRIES}; the next sweep"
            note += " tries again"
        rows.append(f"| error | [{r['name']}]({r['html_url']}) | not read | {note} |")
    return "\n".join(rows) + "\n"


def _notice(path: Path, posts: dict[str, dict[str, Any]]) -> None:
    if posts:
        path.write_text(f"::notice title={POSTED}::{json.dumps(posts)}\n")


def report(
    out: Path,
    result: Result,
    before: dict[str, dict[str, Any]],
    until: datetime,
    repo_url: str,
) -> None:
    """Writes slack.json, posts.txt, posts.sent.txt, and summary.md to out."""
    kept = repeats(result, before, until)
    _notice(out / "posts.txt", kept)
    post = digest(result, repo_url)
    if post:
        (out / "slack.json").write_text(json.dumps({"text": post.text}))
        _notice(out / "posts.sent.txt", record(kept, post.sent, until))
    (out / "summary.md").write_text(summary(result))


def main(argv: list[str]) -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--run-id", type=int, required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args(argv[1:])
    repo = os.environ["GITHUB_REPOSITORY"]
    root = Path(__file__).resolve().parents[1]
    flakes = json.loads((root / "flakes.json").read_text())
    since, until = window(gh.api, repo, args.run_id)
    sweeper = Sweep(
        api=gh.api,
        write=lambda *a: gh.api(*a, retry=False),
        repo=repo,
        flakes=flakes,
        dry_run=args.dry_run,
    )
    result = sweep(sweeper, since, until, unread(gh.api, repo), holds(gh.api, repo))
    if result.unread:
        print(f"::notice title={UNREAD}::{json.dumps(result.unread)}")
    if result.holds:
        # A workflow command reads % as the start of an escape.
        held = json.dumps(result.holds).replace("%", "%25")
        print(f"::notice title={HELD}::{held}")
    args.out.mkdir(parents=True, exist_ok=True)
    report(
        args.out,
        result,
        posted(gh.api, repo),
        until,
        f"https://github.com/{repo}",
    )
    (args.out / "issues.json").write_text(json.dumps(sweeper.touched, indent=2))


if __name__ == "__main__":
    main(sys.argv)
