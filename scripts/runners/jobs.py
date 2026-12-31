#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""What every runner is working on and what is waiting to be picked up. Job starts and
finishes arrive as workflow_job deliveries; step transitions have no webhook, so the
runs that are running are polled for them."""

import re
from collections import Counter
from concurrent.futures import Executor, Future
from datetime import datetime
from typing import NamedTuple, Self

import synnax as sy

from github import GitHub
from log import Log
from pools import Pool, pool_of

# Distinct runs polled for step detail per cycle. At a 5 s cycle this is 3600 calls an
# hour, which leaves room under GitHub's 5000 for the runner status poll.
STEP_RUNS_PER_CYCLE = 5
# How often the queued set is rebuilt from the API, so a delivery GitHub never landed
# cannot leave the scaler acting on a job that no longer exists.
RESYNC_INTERVAL = 5 * sy.TimeSpan.MINUTE
# A stop of a runner's instance this long after its job failed may have cut the job
# short: the runner fails the job the moment the instance starts to shut down.
CUT_WINDOW = 5 * sy.TimeSpan.MINUTE
NO_WAIT = sy.TimeSpan(0)


class Queued(NamedTuple):
    """A job that waits for a runner."""

    labels: set[str]
    since: sy.TimeStamp

    @classmethod
    def of(cls, job: dict) -> Self:
        return cls(
            labels=set(job.get("labels", [])),
            since=sy.TimeStamp(datetime.fromisoformat(job["created_at"])),
        )


# The queued jobs by ID, the running jobs, and the jobs that ended without success.
type Fetched = tuple[dict[int, Queued], list[dict], list[dict]]


def view(job: dict) -> dict:
    """The fields of a GitHub job that <runner>_events reports on."""
    return {
        "id": job["id"],
        "run_id": job["run_id"],
        "name": job["name"],
        "url": job["html_url"],
        "branch": job["head_branch"],
        "workflow": job["workflow_name"],
        "steps": job["steps"],
    }


def duration(start: str | None, end: str | None) -> str:
    if not start or not end:
        return "?"
    span = sy.TimeStamp(datetime.fromisoformat(end)).span(
        sy.TimeStamp(datetime.fromisoformat(start))
    )
    return str(span.trunc(sy.TimeSpan.SECOND)) if span >= sy.TimeSpan.SECOND else "<1s"


def title(view: dict) -> str:
    """<workflow> / <job>"""
    # A run name can trail the workflow name, as in "Test - Integration 2886/merge".
    workflow = re.split(r"\s+(?=\S*[\d/])", view["workflow"])[0]
    workflow = re.sub(r"\s+", "", workflow)
    return f"{workflow} / {view['name']}"


def ref(branch: str) -> str:
    """The pull request, the ticket, or the name of a branch."""
    if queued := re.fullmatch(r"gh-readonly-queue/.+/pr-(\d+)-[0-9a-f]+", branch):
        return f"#{queued.group(1)}"
    if key := re.match(r"[A-Za-z]+-\d+", branch):
        return key.group()
    return branch


def step_events(*, before: list[dict], after: list[dict]) -> list[str]:
    """One line per step that changed since before."""
    seen = {s["number"]: (s["status"], s["conclusion"]) for s in before}
    lines = []
    for s in after:
        if (s["status"], s["conclusion"]) == seen.get(s["number"]):
            continue
        if s["status"] == "in_progress":
            lines.append(f"{s['name']} started")
        elif s["status"] == "completed" and s["conclusion"] != "skipped":
            taken = duration(s["started_at"], s["completed_at"])
            lines.append(f"{s['name']} {s['conclusion']} {taken}")
    return lines


def started_line(view: dict) -> str:
    return f"{title(view)} started  {ref(view['branch'])}  {view['url']}"


def completed_line(job: dict) -> str:
    """The URL is left off a success."""
    current = view(job)
    taken = duration(job.get("started_at"), job.get("completed_at"))
    text = f"{title(current)} {job['conclusion']} {taken}  {ref(current['branch'])}"
    return text if job["conclusion"] == "success" else f"{text}  {current['url']}"


class Jobs:
    """Holds the job each runner is running and every job that waits for one. Both
    are driven by deliveries; the step poll doubles as the reconciler, finishing a job
    whose completed delivery never arrived."""

    def __init__(self, *, github: GitHub, log: Log, pool: Executor) -> None:
        self.github = github
        self.log = log
        self.pool = pool
        self.syncing: Future[Fetched] | None = None
        self.active: dict[str, dict] = {}
        self.queued: dict[int, Queued] = {}
        # The jobs the last queue read found queued, and when that read started.
        self.read: set[int] = set()
        self.read_at = sy.TimeStamp(0)
        self.reading = sy.TimeStamp(0)
        # Rotates the step poll over the active runs when there are more than a cycle
        # can afford.
        self.cursor = 0
        self.synced: sy.TimeStamp | None = None
        # Set once a queue read has landed, so the queue holds every waiting job.
        self.ready = False
        # Deliveries applied while a resync reads, replayed over its older snapshot.
        self.pending: list[dict] = []
        # The run of the last failed job of each runner, and when the job ended.
        self.failed: dict[str, tuple[int, sy.TimeStamp]] = {}
        # The jobs that the last queue read found ended without success.
        self.unsuccessful: list[dict] = []

    def queue(self, job: dict, *, action: object) -> None:
        if action == "queued":
            self.queued[job["id"]] = Queued.of(job)
        else:
            self.queued.pop(job["id"], None)

    def apply(self, deliveries: list[dict]) -> dict[str, list[str]]:
        """Folds in a batch of workflow_job deliveries, returning the event lines they
        produced per runner."""
        events: dict[str, list[str]] = {}
        for payload in deliveries:
            job = payload.get("workflow_job")
            if not isinstance(job, dict):
                continue
            action = payload.get("action")
            self.queue(job, action=action)
            if self.syncing is not None:
                self.pending.append(payload)
            if action == "queued":
                continue
            runner = job.get("runner_name")
            if runner is None:
                continue
            current = view(job)
            if action == "in_progress":
                self.active[runner] = current
                lines = events.setdefault(runner, [])
                lines.append(started_line(current))
                lines.extend(step_events(before=[], after=job["steps"]))
            elif action == "completed":
                self.finish(job)
                last = self.active.get(runner)
                lines = events.setdefault(runner, [])
                # A late completion of an earlier job leaves the current one active.
                if last is not None and last["id"] == job["id"]:
                    del self.active[runner]
                    lines.extend(step_events(before=last["steps"], after=job["steps"]))
                lines.append(completed_line(job))
        return {r: lines for r, lines in events.items() if lines}

    def poll(self) -> dict[str, list[str]]:
        """Refreshes step detail for the runs that are running, a slice at a time."""
        runs = sorted({j["run_id"] for j in self.active.values()})
        if not runs:
            self.cursor = 0
            return {}
        take = min(STEP_RUNS_PER_CYCLE, len(runs))
        self.cursor %= len(runs)
        chosen = (runs + runs)[self.cursor : self.cursor + take]
        self.cursor += take
        events: dict[str, list[str]] = {}
        for run in chosen:
            try:
                jobs = self.github.run_jobs(run)
            except Exception as e:
                self.log.error(f"run {run} jobs", e)
                continue
            for job in jobs:
                self.absorb(job, events=events)
        return {r: lines for r, lines in events.items() if lines}

    def absorb(self, job: dict, *, events: dict[str, list[str]]) -> None:
        runner = job.get("runner_name")
        last = self.active.get(runner) if runner is not None else None
        if runner is None or last is None or last["id"] != job["id"]:
            return
        lines = events.setdefault(runner, [])
        lines.extend(step_events(before=last["steps"], after=job["steps"]))
        if job["status"] == "completed":
            # The completed delivery never arrived, so finish the job from the poll.
            del self.active[runner]
            self.finish(job)
            lines.append(completed_line(job))
        else:
            self.active[runner] = view(job)

    def finish(self, job: dict) -> None:
        """Keeps the run of a failed job, and drops an earlier failure of the runner
        once any later job ends."""
        if job.get("conclusion") == "failure" and job.get("completed_at"):
            ended = sy.TimeStamp(datetime.fromisoformat(job["completed_at"]))
            self.failed[job["runner_name"]] = (job["run_id"], ended)
        else:
            self.failed.pop(job["runner_name"], None)

    def cut_short(
        self, now: sy.TimeStamp
    ) -> dict[str, tuple[int, sy.TimeStamp | None]]:
        """The jobs that a stop of the runner's instance now would have cut short: the
        run of each runner's job in progress, with no end, or of its job that failed
        within CUT_WINDOW before now, with the time it ended."""
        self.failed = {
            r: (run, ended)
            for r, (run, ended) in self.failed.items()
            if now.span(ended) < CUT_WINDOW
        }
        active = {r: (job["run_id"], None) for r, job in self.active.items()}
        return {**self.failed, **active}

    def counts(
        self,
        *,
        now: sy.TimeStamp | None = None,
        waited: sy.TimeSpan = NO_WAIT,
    ) -> dict[Pool, int]:
        """Queued jobs per pool that have waited at least waited by now."""
        pools: Counter[Pool] = Counter()
        for job in self.queued.values():
            pool = pool_of(job.labels)
            if pool is None:
                continue
            if now is None or now.span(job.since) >= waited:
                pools[pool] += 1
        return dict(pools)

    def waits(self, now: sy.TimeStamp) -> dict[Pool, int]:
        """Seconds the oldest queued job of each pool has waited."""
        oldest: dict[Pool, sy.TimeStamp] = {}
        for job in self.queued.values():
            pool = pool_of(job.labels)
            if pool is not None:
                oldest[pool] = min(oldest.get(pool, job.since), job.since)
        return {p: int(now.span(since).seconds) for p, since in oldest.items()}

    def stuck(self, *, after: sy.TimeSpan) -> list[set[str]]:
        """The labels of the queued jobs that the last queue read found queued after
        they had waited at least after. A job that a runner takes without a delivery
        stays queued until the next read, so it can count until then."""
        return [
            job.labels
            for id, job in self.queued.items()
            if id in self.read and self.read_at.span(job.since) >= after
        ]

    def resync(self, now: sy.TimeStamp) -> None:
        """Rebuilds the queued jobs from the API and adds the running jobs that no
        delivery reported, at most once per RESYNC_INTERVAL. The API reads run on pool,
        since hundreds of runs take minutes, and land on the first call after they
        finish."""
        if self.syncing is None:
            if self.synced is not None and now.span(self.synced) < RESYNC_INTERVAL:
                return
            # Stamped before the calls, so a failure waits out the interval instead of
            # retrying every cycle.
            self.synced = self.reading = now
            self.syncing = self.pool.submit(self.fetch)
        if not self.syncing.done():
            return
        syncing, self.syncing = self.syncing, None
        pending, self.pending = self.pending, []
        try:
            queued, running, self.unsuccessful = syncing.result()
        except Exception as e:
            self.log.error("queued resync", e)
            return
        self.queued = queued
        self.read = set(queued)
        self.read_at = self.reading
        self.ready = True
        for payload in pending:
            self.queue(payload["workflow_job"], action=payload.get("action"))
        done = {
            p["workflow_job"]["id"] for p in pending if p.get("action") == "completed"
        }
        # Restores the jobs that started before a restart.
        for job in running:
            if job["id"] not in done:
                self.active.setdefault(job["runner_name"], view(job))

    def drain_unsuccessful(self) -> list[dict]:
        """Takes the jobs of unfinished runs that the last queue read found ended
        without success, which covers a completed delivery that never arrived."""
        taken, self.unsuccessful = self.unsuccessful, []
        return taken

    def fetch(self) -> Fetched:
        queued: dict[int, Queued] = {}
        running: list[dict] = []
        unsuccessful: list[dict] = []
        for run in self.github.unfinished_runs():
            for job in self.github.run_jobs(run):
                if job["status"] == "queued":
                    queued[job["id"]] = Queued.of(job)
                elif job["status"] == "in_progress" and job.get("runner_name"):
                    running.append(job)
                elif job["status"] == "completed" and job["conclusion"] not in (
                    "success",
                    "skipped",
                ):
                    unsuccessful.append(job)
        return queued, running, unsuccessful
