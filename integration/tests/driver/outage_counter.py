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
) -> int:
    """Checks that the counts of one run of a task miss none but the ones at the start
    of outage.

    :returns: The counts missing at the start of outage.
    :raises AssertionError: If the counts break the rule.
    """
    check_gap(channel, times, outage=outage, spacing=SPACING)
    steps = np.diff(counts)
    jumps = np.flatnonzero(steps != 1)
    if len(jumps) == 0:
        return 0
    at = sy.Timestamp(int(times[jumps[0]]))
    if len(jumps) > 1 or not at_start(at, outage, SPACING):
        raise AssertionError(f"{channel} skips or repeats counts at {jumps.tolist()}")
    return loss(int(steps[jumps[0]]) - 1, outage=outage, period=PERIOD)


def delete_arcs(client: sy.Synnax, name: str) -> None:
    """Deletes each Arc named name."""
    if arcs := client.arcs.retrieve(names=[name]):
        client.arcs.delete([arc.key for arc in arcs])


def start_counter(
    client: sy.Synnax,
    rack: sy.rack.Key,
    channel: str,
    *,
    auto_start: bool = False,
    body: str = "",
) -> tuple[sy.Arc, sy.Task]:
    """Starts an Arc on rack that writes 1, 2, 3 and so on to channel, one count each
    PERIOD, and waits until its first samples reach the Core. Creates the channel if it
    does not exist, and replaces each Arc named channel.

    :param body: More statements of the function that counts, which reads the count as
        `count`.
    :returns: The Arc and its task.
    """
    index = create_time_index(client, f"{channel}_time")
    client.channels.create(
        name=channel,
        data_type=sy.DataType.INT64,
        index=index.key,
        retrieve_if_name_exists=True,
    )
    # An Arc that a failed run left on a Core that persists holds the name.
    delete_arcs(client, channel)
    source = f"""
func tick() {{
    count i64 $= 0
    count = count + 1
    {channel} = count
{body}
}}

interval({PERIOD.milliseconds_int}ms) -> tick()
"""
    arc = client.arcs.create(name=channel, text=sy.Text(raw=source), mode="text")
    task = client.arcs.update_task(arc.key, rack=rack, auto_start=auto_start)
    assert task is not None
    start = sy.Timestamp.now()
    task.execute_command("start")
    wait.task(client, task.key, running, since=start, timeout=STATUS_TIMEOUT)
    wait.samples(client, channel, WARM_UP_SAMPLES, since=start, timeout=STATUS_TIMEOUT)
    return arc, task


def read_counts(
    client: sy.Synnax, channel: str, window: sy.TimeRange
) -> tuple[np.ndarray, np.ndarray]:
    """Returns the times and the counts of channel, whose index is `<channel>_time`, in
    window."""
    frame = client.read(window, [f"{channel}_time", channel])
    return (
        frame[f"{channel}_time"].to_numpy().astype(np.int64),
        frame[channel].to_numpy().astype(np.int64),
    )


class CounterCase(OutageCase):
    def start_counter(self, channel: str, *, auto_start: bool = False) -> sy.Task:
        """Starts an Arc as start_counter does, on the rack of the case."""
        _, task = start_counter(
            self.core, self.rack.key, channel, auto_start=auto_start
        )
        return task

    def read_counts(
        self, channel: str, window: sy.TimeRange
    ) -> tuple[np.ndarray, np.ndarray]:
        """Returns the times and the counts of channel in window."""
        return read_counts(self.core, channel, window)
