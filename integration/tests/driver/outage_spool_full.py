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
from framework.utils import create_time_index
from tests.driver.outage_case import (
    Fault,
    Outage,
    OutageCase,
    at_start,
    dropped,
    eventually,
    loss,
)

COUNTER = "outage_full_counter"
PERIOD = 10 * sy.TimeSpan.MILLISECOND
ARC_SOURCE = f"""
func tick() {{
    count i64 $= 0
    count = count + 1
    {COUNTER} = count
}}

interval({PERIOD.milliseconds_int}ms) -> tick()
"""

# The longest normal time between two samples of the counter.
SPACING = 250 * sy.TimeSpan.MILLISECOND
OUTAGE = 70 * sy.TimeSpan.SECOND
QUEUE_SIZE = 32_000
# The most samples that the queue holds, as a queued frame takes more than 320 bytes.
QUEUE_SAMPLES = QUEUE_SIZE // 320
WARM_UP_SAMPLES = 100
# The samples after the outage that show that the task runs as before.
AFTER_SAMPLES = 500
STATUS_TIMEOUT = 30 * sy.TimeSpan.SECOND
DRAIN_TIMEOUT = 2 * sy.TimeSpan.MINUTE


def _running(status: sy.task.Status) -> bool:
    return status.details is not None and status.details.running


def check_drops(
    times: np.ndarray, counts: np.ndarray, *, outage: Outage, reported: int
) -> None:
    """Checks that the counts at times miss none but a run at the start of outage and
    the reported ones that came once the spool was full.

    :raises AssertionError: If the counts break the rule.
    """
    times, counts = times.astype(np.int64), counts.astype(np.int64)
    steps = np.diff(counts)
    gaps = np.flatnonzero(steps != 1)
    spans = [f"{steps[i] - 1} after {sy.Timestamp(int(times[i]))}" for i in gaps]
    if (steps <= 0).any():
        raise AssertionError(f"{COUNTER} repeats or goes back: {spans}")
    spacing = np.diff(times)
    if (spacing <= 0).any() or (spacing[steps == 1] > int(SPACING)).any():
        raise AssertionError(f"The times of {COUNTER} do not fit its counts")
    if len(gaps) > 0 and at_start(sy.Timestamp(int(times[gaps[0]])), outage, SPACING):
        loss(int(steps[gaps[0]]) - 1, outage=outage, period=PERIOD)
        gaps = gaps[1:]
    missing = int((steps[gaps] - 1).sum())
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


class _OutageSpoolFull(OutageCase):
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
        index = create_time_index(self.core, f"{COUNTER}_time")
        self.core.channels.create(
            name=COUNTER, data_type=sy.DataType.INT64, index=index.key
        )

    def run(self) -> None:
        arc = self.core.arcs.create(
            name="outage_spool_full", text=sy.Text(raw=ARC_SOURCE), mode="text"
        )
        task = self.core.arcs.update_task(arc.key, rack=self.rack.key)
        assert task is not None
        start = sy.Timestamp.now()
        task.execute_command("start")
        wait.task(self.core, task.key, _running, since=start, timeout=STATUS_TIMEOUT)
        wait.samples(
            self.core, COUNTER, WARM_UP_SAMPLES, since=start, timeout=STATUS_TIMEOUT
        )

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
            frame = self.core.read(window, [f"{COUNTER}_time", COUNTER])
            status = self.core.tasks.retrieve(task.key, include_status=True).status
            check_drops(
                frame[f"{COUNTER}_time"].to_numpy(),
                frame[COUNTER].to_numpy(),
                outage=outage,
                reported=dropped(status),
            )

        eventually(check, DRAIN_TIMEOUT)
        status = self.core.tasks.retrieve(task.key, include_status=True).status
        assert status is not None
        if not _running(status):
            self.fail(f"The task does not run after the outage: {status}")
        self.log(f"The Driver dropped {dropped(status)} frames")


class OutageSpoolFullKill(_OutageSpoolFull):
    fault = Fault.KILL


class OutageSpoolFullStall(_OutageSpoolFull):
    fault = Fault.STALL
