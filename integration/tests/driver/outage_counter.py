#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""An Arc that counts through an outage, so each sample that is lost shows as a skip in
the counts. It needs no device."""

import numpy as np

import synnax as sy
from framework import wait
from framework.utils import create_time_index
from tests.driver.outage_case import (
    Outage,
    OutageCase,
    at_start,
    check_gap,
    loss,
)

PERIOD = 10 * sy.TimeSpan.MILLISECOND
# The longest normal time between two samples of a counter.
SPACING = 250 * sy.TimeSpan.MILLISECOND
WARM_UP_SAMPLES = 100
STATUS_TIMEOUT = 30 * sy.TimeSpan.SECOND


def running(status: sy.task.Status) -> bool:
    return status.details is not None and status.details.running


def check_run(
    channel: str, times: np.ndarray, counts: np.ndarray, *, outage: Outage
) -> None:
    """Checks that the counts of one run of a task miss none but the ones at the start
    of outage.

    :raises AssertionError: If the counts break the rule.
    """
    check_gap(channel, times, outage=outage, spacing=SPACING)
    steps = np.diff(counts)
    jumps = np.flatnonzero(steps != 1)
    if len(jumps) == 0:
        return
    at = sy.Timestamp(int(times[jumps[0]]))
    if len(jumps) > 1 or not at_start(at, outage, SPACING):
        raise AssertionError(f"{channel} skips or repeats counts at {jumps.tolist()}")
    loss(int(steps[jumps[0]]) - 1, outage=outage, period=PERIOD)


class CounterCase(OutageCase):
    def start_counter(self, channel: str, *, auto_start: bool = False) -> sy.Task:
        """Starts an Arc that writes 1, 2, 3 and so on to a new channel, one count each
        PERIOD, and waits until its first samples reach the Core."""
        index = create_time_index(self.core, f"{channel}_time")
        self.core.channels.create(
            name=channel, data_type=sy.DataType.INT64, index=index.key
        )
        source = f"""
func tick() {{
    count i64 $= 0
    count = count + 1
    {channel} = count
}}

interval({PERIOD.milliseconds_int}ms) -> tick()
"""
        arc = self.core.arcs.create(name=channel, text=sy.Text(raw=source), mode="text")
        task = self.core.arcs.update_task(
            arc.key, rack=self.rack.key, auto_start=auto_start
        )
        assert task is not None
        start = sy.Timestamp.now()
        task.execute_command("start")
        wait.task(self.core, task.key, running, since=start, timeout=STATUS_TIMEOUT)
        wait.samples(
            self.core, channel, WARM_UP_SAMPLES, since=start, timeout=STATUS_TIMEOUT
        )
        return task

    def read_counts(
        self, channel: str, window: sy.TimeRange
    ) -> tuple[np.ndarray, np.ndarray]:
        """Returns the times and the counts of channel in window."""
        frame = self.core.read(window, [f"{channel}_time", channel])
        return (
            frame[f"{channel}_time"].to_numpy().astype(np.int64),
            frame[channel].to_numpy().astype(np.int64),
        )
