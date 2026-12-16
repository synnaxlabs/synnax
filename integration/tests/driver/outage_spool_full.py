#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Mapping

import numpy as np

import synnax as sy
from framework import wait
from tests.driver.outage_case import (
    GAP_MARGIN,
    Fault,
    Outage,
    at_start,
    dropped,
    eventually,
    loss,
)
from tests.driver.outage_counter import (
    PERIOD,
    SPACING,
    STATUS_TIMEOUT,
    CounterCase,
    running,
)

COUNTER = "outage_full_counter"
OUTAGE = 70 * sy.TimeSpan.SECOND
QUEUE_SIZE = 32_000
# The most samples that the queue holds, as a queued frame takes more than 320 bytes.
QUEUE_SAMPLES = QUEUE_SIZE // 320
# The samples after the outage that show that the task runs as before.
AFTER_SAMPLES = 500
# The longest time that the Driver may drop samples once the Core is back: the 5 s
# between two of its tries to reach the Core, then the time to free the spool.
RECOVERY = 5 * sy.TimeSpan.SECOND + GAP_MARGIN
DRAIN_TIMEOUT = 2 * sy.TimeSpan.MINUTE


def check_drops(
    times: np.ndarray, counts: np.ndarray, *, outage: Outage, reported: int
) -> None:
    """Checks that the counts at times miss none but a run at the start of outage and
    the reported ones that came once the spool was full.

    :raises AssertionError: If the counts break the rule.
    """
    steps = np.diff(counts)
    gaps = np.flatnonzero(steps != 1)
    spans = [f"{steps[i] - 1} after {sy.Timestamp(int(times[i]))}" for i in gaps]
    if (steps <= 0).any():
        raise AssertionError(f"{COUNTER} repeats or goes back: {spans}")
    spacing = np.diff(times)
    if (spacing <= 0).any() or (spacing[steps == 1] > int(SPACING)).any():
        raise AssertionError(f"The times of {COUNTER} do not fit its counts")
    missing = int((steps[gaps] - 1).sum())
    # The spool can fill soon after the start window of a stall. So the first gap is the
    # start gap only when the reported drops do not include it.
    if (
        len(gaps) > 0
        and missing != reported
        and at_start(sy.Timestamp(int(times[gaps[0]])), outage, SPACING)
    ):
        missing -= loss(int(steps[gaps[0]]) - 1, outage=outage, period=PERIOD)
        gaps = gaps[1:]
    if missing == 0 or missing != reported:
        raise AssertionError(
            f"{COUNTER} misses {missing} samples after the spool filled, but the task "
            f"reports {reported}: {spans}"
        )
    # The frame that finds the spool full drops, but the queue can still have room for
    # some frames after it.
    if gaps[-1] - gaps[0] > QUEUE_SAMPLES:
        raise AssertionError(f"The Driver kept new samples over old ones: {spans}")
    if times[gaps[-1]] >= int(outage.end):
        raise AssertionError(f"{COUNTER} misses samples after the outage: {spans}")
    resumed = sy.Timestamp(int(times[gaps[-1] + 1]))
    if resumed > outage.end + RECOVERY:
        raise AssertionError(
            f"The Driver drops samples until {resumed}, over {RECOVERY} after the end "
            f"of the outage at {outage.end}: {spans}"
        )


class _OutageSpoolFull(CounterCase):
    """An Arc counts through an outage that fills the spool and the queue. The Core
    gets the oldest counts of the outage, and the task status reports each count that
    the Driver dropped."""

    # The spool holds about 35 s of counts. That is more than the 30 s that the Driver
    # takes to find a stall, as a full spool makes the Arc wait on a Core that still
    # seems reachable. It is less than the rest of the outage.
    driver_outage: Mapping[str, str | int | float] | None = {
        "queue_size": QUEUE_SIZE,
        "spool_size": 150_000,
        "spool_segment_size": 64_000,
        "spool_sync_size": 16_000,
    }

    def setup(self) -> None:
        self.set_manual_timeout(300)
        super().setup()

    def run(self) -> None:
        start = sy.Timestamp.now()
        task = self.start_counter(COUNTER)

        outage = self.outage(OUTAGE)
        wait.samples(
            self.core,
            COUNTER,
            AFTER_SAMPLES,
            since=outage.end,
            timeout=STATUS_TIMEOUT,
        )
        window = sy.TimeRange(start, sy.Timestamp.now())

        def check() -> None:
            times, counts = self.read_counts(COUNTER, window)
            status = self.core.tasks.retrieve(task.key, include_status=True).status
            check_drops(times, counts, outage=outage, reported=dropped(status))

        eventually(check, DRAIN_TIMEOUT)
        status = self.core.tasks.retrieve(task.key, include_status=True).status
        assert status is not None
        if not running(status):
            self.fail(f"The task does not run after the outage: {status}")
        self.log(f"The Driver dropped {dropped(status)} frames")


class OutageSpoolFullKill(_OutageSpoolFull):
    fault = Fault.KILL


class OutageSpoolFullStall(_OutageSpoolFull):
    fault = Fault.STALL
