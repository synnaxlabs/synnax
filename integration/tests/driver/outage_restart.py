#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from framework import wait
from framework.utils import hold
from tests.driver.outage_case import (
    Fault,
    eventually,
    gap_bound,
)
from tests.driver.outage_counter import (
    SPACING,
    STATUS_TIMEOUT,
    CounterCase,
    check_run,
)
from tests.driver.task import is_running

AUTO = "outage_restart_auto"
MANUAL = "outage_restart_manual"
# The time that the tasks run in the outage after the Driver finds it.
SPOOLED = 10 * sy.TimeSpan.SECOND
# The time that the restarted Driver runs without its Core, in which a task could start.
WITHOUT_CORE = 10 * sy.TimeSpan.SECOND
# The samples of the task with auto start in which the other task could start too.
AFTER_SAMPLES = 500
DRAIN_TIMEOUT = 2 * sy.TimeSpan.MINUTE


def is_stopped(status: sy.task.Status) -> bool:
    return status.details is not None and not status.details.running


class _OutageRestart(CounterCase):
    """The Driver restarts during an outage. The counts that two Arcs took before the
    restart reach the Core. Only the Arc with auto start runs again, once the Core is
    back."""

    def _restart(self) -> None:
        hold(SPOOLED, reason="the outage data that the Driver takes before its restart")
        assert self._driver is not None
        self._stopping = sy.Timestamp.now()
        stopped = self._driver.restart()
        self._restarted = sy.Timestamp.now()
        self.log(f"The Driver restarted in {self._restarted - self._stopping}")
        if not stopped:
            self.fail("The Driver did not stop in time")
        hold(WITHOUT_CORE, reason="a task could start without the Core")
        self._without_core = sy.Timestamp.now()

    def run(self) -> None:
        start = sy.Timestamp.now()
        auto = self.start_counter(AUTO, auto_start=True)
        manual = self.start_counter(MANUAL)

        length = gap_bound(self.fault) + SPOOLED
        outage = self.outage(length, during=self._restart)
        # The Core comes back after the outage length and after _restart returns. The
        # Driver may reconnect before outage.end, so the runs split at its restart.
        back = max(outage.start + length, self._without_core)
        wait.task(
            self.core,
            auto.key,
            is_running,
            since=self._restarted,
            timeout=STATUS_TIMEOUT,
        )
        wait.task(
            self.core,
            manual.key,
            is_stopped,
            since=self._restarted,
            timeout=STATUS_TIMEOUT,
        )
        wait.samples(
            self.core,
            AUTO,
            AFTER_SAMPLES,
            since=self._restarted,
            timeout=STATUS_TIMEOUT,
        )
        end = sy.Timestamp.now()

        def check() -> None:
            for channel in (AUTO, MANUAL):
                times, counts = self.read_counts(
                    channel, sy.TimeRange(start, self._restarted)
                )
                check_run(channel, times, counts, outage=outage)
                last = sy.Timestamp(int(times[-1]))
                if last < self._stopping - SPACING:
                    raise AssertionError(
                        f"{channel} ends at {last}, before the stop of the Driver at "
                        f"{self._stopping}"
                    )

        eventually(check, DRAIN_TIMEOUT)

        after = sy.TimeRange(self._restarted, end)
        times, counts = self.read_counts(AUTO, after)
        if counts[0] != 1:
            self.fail(f"{AUTO} starts again at {counts[0]}, not 1")
        first = sy.Timestamp(int(times[0]))
        if first < back:
            self.fail(
                f"{AUTO} starts again at {first}, before the Core is back at {back}"
            )
        check_run(AUTO, times, counts, outage=outage)
        times, _ = self.read_counts(MANUAL, after)
        if len(times) > 0:
            self.fail(f"{MANUAL} has {len(times)} samples after the restart")
        self.check_spool_delivered()


class OutageRestartKill(_OutageRestart):
    fault = Fault.KILL


class OutageRestartStall(_OutageRestart):
    fault = Fault.STALL
