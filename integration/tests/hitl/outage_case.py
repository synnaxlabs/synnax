#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Outages of the link between the Driver of another machine of the HITL station and
the Core of the station. The Core keeps running, so the test reads it through the
outage, and the Core marks the rack as lost."""

from abc import abstractmethod

import numpy as np

import synnax as sy
from framework import wait
from tests.driver.outage_case import (
    Fault,
    Outage,
    check_gap,
    dropped,
    gap_bound,
    hold_outage,
    rack_running,
    start_loss,
)
from tests.driver.outage_counter import SPACING, STATUS_TIMEOUT
from tests.driver.task import is_running
from tests.hitl.remote_driver import RemoteDriver, RemoteDriverCase

LOST = "Driver not running"
"""The message of the rack status that the Core writes when it stops hearing from the
Driver."""
# The time after the gap bound that the outage lasts, so a lost outage shows.
PAST_BOUND = 10 * sy.TimeSpan.SECOND
# The Core marks a rack as lost once it is silent for one health check of 5 s, and it
# checks that often.
_LOST_TIMEOUT = 30 * sy.TimeSpan.SECOND
_RECONNECT_TIMEOUT = 1 * sy.TimeSpan.MINUTE
DRAIN_TIMEOUT = 2 * sy.TimeSpan.MINUTE


def read_times(client: sy.Synnax, channel: str, window: sy.TimeRange) -> np.ndarray:
    """Returns the times of the samples of channel in window."""
    return client.read(window, [channel]).time(channel).to_numpy().astype(np.int64)


def check_rate(
    channel: str,
    times: np.ndarray,
    *,
    rate: sy.Rate,
    frame: int,
    outage: Outage,
) -> int:
    """Checks that the times of a hardware-timed read at rate have no gap but one at the
    start of outage, and that their count is rate times span less that gap. The Driver
    steers the times of each frame to its clock, so the count may differ by up to frame
    samples.

    :returns: The samples missing at the start of outage.
    :raises AssertionError: If the times break the rule.
    """
    check_gap(channel, times, outage=outage, spacing=SPACING)
    # A gap shorter than SPACING passes check_gap, but its samples still count.
    missing = start_loss(times, outage=outage, period=rate.period, spacing=SPACING)
    span = sy.TimeSpan(int(times[-1]) - int(times[0]))
    expected = round(int(span) / int(rate.period)) + 1 - missing
    if abs(len(times) - expected) > frame:
        raise AssertionError(
            f"{channel} has {len(times)} samples over {span}, but {rate} less the "
            f"{missing} samples of the gap gives {expected}"
        )
    return missing


def _lost(status: sy.rack.Status) -> bool:
    return status.variant == "warning" and status.message == LOST


class RemoteOutageCase[DriverT: RemoteDriver](RemoteDriverCase[DriverT]):
    """Cuts the link between the Driver of machine and the Core by fault. A subclass
    sets fault and makes the cut and the join."""

    fault: Fault

    def setup(self) -> None:
        self.set_manual_timeout(300)
        super().setup()

    @abstractmethod
    def cut(self) -> None:
        """Cuts the link by the fault of the case."""

    @abstractmethod
    def join(self) -> None:
        """Joins the link again. Does nothing when the link is whole."""

    def outage(self, since: sy.Timestamp) -> Outage:
        """Cuts the link for the gap bound of the fault and PAST_BOUND more. Checks that
        the Core marks the rack as lost during the outage, and that the Driver reports
        itself running on the same rack after it.

        :param since: A time before the outage at which the Driver ran.
        """

        def lost() -> None:
            wait.rack(
                self.client,
                _lost,
                key=self.rack.key,
                since=since,
                timeout=_LOST_TIMEOUT,
            )
            self.log("The Core marks the rack as lost")

        length = gap_bound(self.fault) + PAST_BOUND
        self.log(f"Starting a {self.fault.value} outage of {length}")
        outage = hold_outage(
            self.fault, length, cut=self.cut, join=self.join, during=lost
        )
        wait.rack(
            self.client,
            rack_running,
            key=self.rack.key,
            since=outage.end,
            timeout=_RECONNECT_TIMEOUT,
        )
        self.log("The Driver reconnected")
        return outage

    def check_running(self, tasks: list[sy.task.Key], outage: Outage) -> None:
        """Checks that each of tasks reports itself running after outage, as the Driver
        sends its statuses again."""
        for key in tasks:
            wait.task(
                self.client, key, is_running, since=outage.end, timeout=STATUS_TIMEOUT
            )

    def check_dropped(self, task: sy.task.Key, frames: int) -> None:
        """Fails if task reports more dropped frames than frames, those of its gap. A
        caller rounds the frames of a gap measured in samples: steering moves its ends
        by much less than half a frame, and a ceiling would let one more drop pass."""
        found = self.client.tasks.retrieve(task, include_status=True)
        if (reported := dropped(found.status)) > frames:
            self.fail(f"{found.name} reports {reported} dropped frames, over its gap")

    def teardown(self) -> None:
        try:
            with self._try_to("join the link to the Core"):
                self.join()
        finally:
            super().teardown()
