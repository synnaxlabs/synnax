#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""An Arc program that closes a control loop through the wiring of the HITL station."""

from abc import abstractmethod
from typing import Unpack

import numpy as np

import synnax as sy
from framework.test_case import Config
from tests.arc.arc import ArcCase
from tests.driver.task import DriverTask, delete_channels
from tests.hitl.ethercat import START_TIMEOUT

_DURATION = 10 * sy.TimeSpan.SECOND
# An Arc on the cRIO acts on its first frame up to 70 ms after it reports that it runs.
_STARTUP = sy.TimeSpan.SECOND
_MIN_FLIPS = 20


class ArcLoopCase(ArcCase):
    """Starts a read task of an input and a write task of the output wired to it, then
    deploys arc_source, which sets the output to the other level of the input. So the
    input flips once each round trip through the read task, the Core, the Arc, and the
    write task. Fails when one round trip takes longer than max_round_trip.

    For hardware on another machine, mix in after a RemoteDriverCase, whose setup starts
    the Driver of the machine and sets rack. Otherwise, override arc_rack.
    """

    SAMPLE_RATE = 1000 * sy.Rate.HZ
    STREAM_RATE = 200 * sy.Rate.HZ
    input_channel: str
    """The channel of the input, which the read task writes."""
    channels: list[str]
    """The channels of the tasks, which teardown deletes."""
    threshold: float
    """The value between the two levels of the input."""
    # Twice the worst round trip on the station, which was 25 ms at 200 frames a second.
    max_round_trip = 50 * sy.TimeSpan.MILLISECOND
    subscribe_channels: list[str] = []
    _tasks: list[DriverTask[sy.task.StartConfig]]

    def __init__(self, **kwargs: Unpack[Config]) -> None:
        super().__init__(**kwargs)
        self._tasks = []

    @abstractmethod
    def create_tasks(self) -> list[DriverTask[sy.task.StartConfig]]:
        """Returns the read task of input_channel and the write task of the output."""

    def arc_rack(self) -> sy.Rack:
        """Returns the rack of the Driver that runs arc_source. Defaults to the Driver
        of the hardware."""
        return self.rack

    def setup(self) -> None:
        for tsk in self.create_tasks():
            self.client.tasks.configure(tsk)
            self._tasks.append(tsk)
            tsk.start(timeout=START_TIMEOUT)
        super().setup()

    def run(self) -> None:
        self.arc_name = self.load_arc(
            self.arc_source,
            name_prefix=self.arc_name_prefix,
            trigger=self.start_cmd_channel,
            performance=self.performance,
            rack=self.arc_rack(),
        )
        try:
            self.verify_sequence_execution()
        finally:
            # The Core deletes an Arc or a task before its Driver stops it, and the
            # Core keeps the channels of a running Arc or task from being deleted.
            with self._try_to(f"stop {self.arc_name}"):
                self.stop_arc_task(self._arc(self.arc_name).task)
            for tsk in self._tasks:
                with self._try_to(f"stop {tsk.name}"):
                    tsk.stop(timeout=START_TIMEOUT)

    def verify_sequence_execution(self) -> None:
        data = self.client.channels.retrieve(self.input_channel)
        stamps: list[np.ndarray] = []
        values: list[np.ndarray] = []
        timer = sy.Timer()
        with self.client.open_streamer([data.key, data.index]) as streamer:
            while timer.elapsed() < _DURATION:
                frame = streamer.read(timeout=1)
                if frame is None or len(frame[data.key]) == 0:
                    continue
                stamps.append(frame[data.index].to_numpy().astype(np.int64))
                values.append(frame[data.key].to_numpy())
        if not stamps:
            self.fail(f"Read no samples of {self.input_channel}")
        times = np.concatenate(stamps)
        high = np.concatenate(values) > self.threshold
        flips = times[1:][high[1:] != high[:-1]]
        if len(flips) < _MIN_FLIPS:
            self.fail(f"{self.input_channel} flipped {len(flips)} times in {_DURATION}")
        # A loop that starts late, or a read task that stops early, leaves it short.
        covered = sy.TimeSpan(int(times[-1] - flips[0]))
        if covered < _DURATION - _STARTUP:
            self.fail(f"{self.input_channel} flipped for {covered} of {_DURATION}")
        trips = np.diff(flips)
        # A loop that stops leaves a gap after its last flip.
        worst = sy.TimeSpan(int(max(trips.max(), times[-1] - flips[-1])))
        self.metrics["round_trips"] = float(len(trips))
        self.metrics["round_trip_median_ms"] = float(np.median(trips)) / 1e6
        self.metrics["round_trip_p99_ms"] = float(np.percentile(trips, 99)) / 1e6
        self.metrics["round_trip_max_ms"] = worst.milliseconds
        if worst > self.max_round_trip:
            self.fail(f"A round trip took {worst}, over {self.max_round_trip}")

    def teardown(self) -> None:
        try:
            # Deletes the Arc, which writes to a channel of the write task.
            super().teardown()
        finally:
            with self._try_to("delete the tasks of the loop"):
                if self._tasks:
                    self.client.tasks.delete([tsk.key for tsk in self._tasks])
            with self._try_to("delete the channels of the loop"):
                found = self.client.channels.retrieve(self.channels)
                delete_channels(self.client, [ch.key for ch in found])
