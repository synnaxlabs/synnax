#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Cancels the CI run of a merge group on its first failed job, which frees the runners
that the other jobs hold."""

import synnax as sy

from github import GitHub, refused
from jobs import ref
from log import Log

WORKFLOW = "CI"
QUEUE = "gh-readonly-queue/"
# A job at its timeout, or that no runner takes, ends as cancelled.
FAILED = ("failure", "timed_out", "cancelled")
# The job that passes once every check of the run passed, and fails when one failed.
GATE = "OK"
RERUN = "merge.rerun.yaml"
# A run waits this long after a call that failed, to spare the API.
RETRY_INTERVAL = sy.TimeSpan.MINUTE


class FailFast:
    """Cancels each attempt of a merge group's CI run once, on its first failed job. On
    the first attempt it also starts Merge - Rerun, which reruns the failed jobs one
    time, so a flaky job keeps the groups behind.

    :param github: Reads and cancels the runs, and starts Merge - Rerun.
    """

    def __init__(self, *, github: GitHub, log: Log) -> None:
        self.github = github
        self.log = log
        # Every run attempt handled or past its checks, by run ID and attempt.
        self.seen: set[tuple[int, int]] = set()
        # The failed job of each attempt to cancel, and when to try next.
        self.waiting: dict[tuple[int, int], tuple[dict, sy.TimeStamp]] = {}

    def step(self, jobs: list[dict], *, now: sy.TimeStamp) -> None:
        """Takes the runs that jobs failed, and cancels each one that is due.

        :param jobs: GitHub jobs that completed, of any run.
        """
        for job in jobs:
            if job["workflow_name"] != WORKFLOW or not job["head_branch"].startswith(
                QUEUE
            ):
                continue
            attempt = (job["run_id"], job["run_attempt"])
            if attempt in self.seen:
                continue
            failed = job["conclusion"] in FAILED
            if failed:
                self.waiting[attempt] = (job, now)
            if failed or job["name"] == GATE:
                self.seen.add(attempt)
        for attempt, (job, at) in list(self.waiting.items()):
            if now < at:
                continue
            try:
                self.stop(job)
            except Exception as e:
                self.log.error(f"cancel of run {job['run_id']}", e)
                if not refused(e):
                    self.waiting[attempt] = (job, now + RETRY_INTERVAL)
                    continue
            del self.waiting[attempt]

    def stop(self, job: dict) -> None:
        run = job["run_id"]
        # Every job of a group that the queue destroyed ends as cancelled.
        if self.github.head(job["head_branch"]) != job["head_sha"]:
            return
        info = self.github.run(run)
        if info["run_attempt"] != job["run_attempt"]:
            return
        if info["status"] != "completed":
            self.github.cancel(run)
        if job["run_attempt"] == 1:
            self.github.dispatch(RERUN, inputs={"run": str(run)})
        self.log(
            f"stopped run {run} of {ref(job['head_branch'])}: {job['name']} "
            f"{job['conclusion']}"
        )
