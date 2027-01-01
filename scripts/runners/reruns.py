#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reruns the failed jobs of a run whose runner's instance stopped during its job
without a stop from the scaler, such as by a spot interruption."""

import json
import urllib.error
from pathlib import Path

import synnax as sy

from github import GitHub
from log import Log

# A run waits this long between two reads of its status, to spare the API.
CHECK_INTERVAL = sy.TimeSpan.MINUTE
# A failed job counts as cut only if it ended after the last poll that found its
# instance running, less this slack for the clocks of GitHub and the controller.
SLACK = 10 * sy.TimeSpan.SECOND
STATE_FILE = Path(__file__).with_name("reruns.json")
# Refusals that a later try can get past.
TRANSIENT = (401, 429)


def outside(
    state: str | None,
    last: tuple[sy.TimeStamp, bool] | None,
    *,
    ended: sy.TimeStamp | None,
) -> bool:
    """Whether an instance in state went down without the scaler, given the scaler's
    last command of it. A start after the job ended follows a stop of the scaler that
    the instance has not left yet."""
    if state not in ("stopping", "stopped"):
        return False
    if last is None:
        return True
    at, start = last
    return start and (ended is None or at < ended)


class Reruns:
    """Once a cut run completes with a failure, reruns its failed jobs. Only the first
    attempt of a run is rerun, so a job that fails again is not rerun in a loop, and a
    run that a person or another workflow reran is left alone. Merge group runs are
    left to Merge - Rerun, which reruns them.

    :param github: Reads the runs and reruns their failed jobs.
    :param path: Holds the waiting runs, so a restart of the controller keeps them.
    """

    def __init__(self, *, github: GitHub, log: Log, path: Path) -> None:
        self.github = github
        self.log = log
        self.path = path
        # The cut runs that have not completed, and when to read each one next.
        self.waiting: dict[int, sy.TimeStamp] = dict.fromkeys(
            read(path), sy.TimeStamp(0)
        )
        # Every run seen cut, so a run is handled once.
        self.seen: set[int] = set(self.waiting)
        # When each runner's instance was last found running.
        self.up: dict[str, sy.TimeStamp] = {}

    def save(self) -> None:
        # Replaced whole, so a stop mid-write leaves the previous file intact.
        tmp = self.path.with_suffix(".tmp")
        tmp.write_text(json.dumps(sorted(self.waiting)))
        tmp.replace(self.path)

    def step(
        self,
        *,
        cut: dict[str, tuple[int, sy.TimeStamp | None]],
        states: dict[str, str],
        found_at: sy.TimeStamp,
        commanded: dict[str, tuple[sy.TimeStamp, bool]],
        now: sy.TimeStamp,
    ) -> None:
        """Takes the run of each cut job whose runner's instance went down without the
        scaler, and reruns the failed jobs of each waiting run that completed.

        :param cut: The run of each runner's job that a stop now would cut short, and
            when the job ended, None while it runs.
        :param states: The EC2 state of each runner's instance.
        :param found_at: When EC2 was read for states.
        :param commanded: The time and value of the scaler's last start (True) or stop
            (False) of each runner's instance.
        """
        before = set(self.waiting)
        self.up |= {r: found_at for r, state in states.items() if state == "running"}
        for runner, (run, ended) in sorted(cut.items()):
            if run in self.seen or not outside(
                states.get(runner), commanded.get(runner), ended=ended
            ):
                continue
            # A job that failed while its instance still ran was not cut by the stop.
            up = self.up.get(runner)
            if ended is not None and up is not None and ended < up - SLACK:
                continue
            self.seen.add(run)
            self.waiting[run] = now
            self.log(f"{runner} stopped outside the scaler during a job of run {run}")
        for run, at in sorted(self.waiting.items()):
            if now < at:
                continue
            self.waiting[run] = now + CHECK_INTERVAL
            try:
                info = self.github.run(run)
            except Exception as e:
                self.log.error(f"run {run}", e)
                continue
            if info["status"] == "completed" and self.finish(run, info):
                del self.waiting[run]
        if set(self.waiting) != before:
            self.save()

    def finish(self, run: int, info: dict) -> bool:
        """Reruns the failed jobs of a completed run when the rules allow it. Returns
        False when the rerun failed and is worth another try. A rerun that landed
        moves the run to attempt 2, which the next try skips."""
        if info["event"] == "merge_group":
            self.log(f"run {run} is a merge group run, leaving it to Merge - Rerun")
            return True
        if info["run_attempt"] != 1:
            self.log(f"run {run} is on attempt {info['run_attempt']}, not rerunning it")
            return True
        if info["conclusion"] != "failure":
            return True
        try:
            self.github.rerun_failed(run)
        except Exception as e:
            self.log.error(f"rerun of run {run}", e)
            return refused(e)
        self.log(f"reran the failed jobs of run {run}")
        return True


def refused(e: Exception) -> bool:
    """Whether GitHub would refuse a rerun the same way again, such as without the
    permission. A revoked token (401) and a rate limit (429) pass."""
    return (
        isinstance(e, urllib.error.HTTPError)
        and 400 <= e.code < 500
        and e.code not in TRANSIENT
    )


def read(path: Path) -> list[int]:
    if not path.exists():
        return []
    return [int(run) for run in json.loads(path.read_text())]
