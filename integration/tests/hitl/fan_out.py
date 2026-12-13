#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Command latency from one write of the Python client to the Drivers of four machines
of the HITL station."""

import time
from dataclasses import dataclass
from typing import Unpack

import synnax as sy
from framework import resources
from framework.streamer import Stream
from framework.test_case import Config
from tests.driver.task import DriverTask, delete_channels
from tests.hitl import crio_arc, cx_arc, latency, server1_arc, server2_arc
from tests.hitl.crio_case import CRIO
from tests.hitl.cx_case import CXCase
from tests.hitl.ethercat import START_TIMEOUT
from tests.hitl.server2_labjack import Server2LabJack

_COMMANDS = 200
# The first commands are slow while the Core opens its relays to the Drivers.
_WARMUP = 10
_TIMEOUT_S = 5
# About twice the worst of five runs on the station. The CX was the slowest Driver, at
# 11.4 ms median and 15.2 ms p99. The spread was 7.9 ms median and 13.1 ms p99.
_MAX_MEDIAN_MS = 25
_MAX_P99_MS = 35
_MAX_SPREAD_MEDIAN_MS = 20
_MAX_SPREAD_P99_MS = 30


@dataclass(frozen=True)
class _Loop:
    """An output of a Driver, wired to an input of the same Driver."""

    name: str
    low: float
    high: float
    threshold: float

    @property
    def cmd(self) -> str:
        return f"hitl_{self.name}_loop_cmd"

    @property
    def input(self) -> str:
        return f"hitl_{self.name}_loop_in"


_LOOPS = [
    _Loop("cx", low=0, high=1, threshold=0.5),
    _Loop("crio", low=0.0, high=5.0, threshold=2.5),
    _Loop("usb6000", low=0, high=1, threshold=0.5),
    _Loop("t7", low=0, high=1, threshold=0.5),
]


class CommandFanOut(CXCase):
    """Commands the looped outputs of the CX, the cRIO, the T7 of server-2, and the
    USB-6000 of the embedded Driver in one write. Times how long each Driver takes until
    its input reaches the new level, and the spread from the first Driver to the last.
    Fails when a median or p99 is over its limit."""

    _tasks: list[DriverTask[sy.task.StartConfig]]

    def __init__(self, **kwargs: Unpack[Config]) -> None:
        super().__init__(**kwargs)
        self._tasks = []

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {
            CRIO.resource,
            Server2LabJack.resource,
            resources.NI,
        }

    def setup(self) -> None:
        super().setup()
        self.start_driver(CRIO)
        self.start_driver(Server2LabJack)
        for tsk in [
            *cx_arc.create_loop_tasks(self.client, self.rack.key),
            *crio_arc.create_loop_tasks(self.client),
            *server1_arc.create_usb6000_loop_tasks(self.client, "CommandFanOut"),
            *server2_arc.create_loop_tasks(self.client),
        ]:
            self.client.tasks.configure(tsk)
            self._tasks.append(tsk)
            tsk.start(timeout=START_TIMEOUT)

    def run(self) -> None:
        latencies_ms: dict[str, list[float]] = {loop.name: [] for loop in _LOOPS}
        spreads_ms: list[float] = []
        with (
            self.client.open_streamer([loop.input for loop in _LOOPS]) as streamer,
            self.client.open_writer(
                sy.Timestamp.now(),
                [name for loop in _LOOPS for name in (loop.cmd, f"{loop.cmd}_time")],
                enable_auto_commit=True,
            ) as writer,
        ):
            for i in range(_WARMUP + _COMMANDS):
                high = i % 2 == 1
                now = sy.Timestamp.now()
                start = time.perf_counter()
                writer.write(
                    {
                        name: value
                        for loop in _LOOPS
                        for name, value in (
                            (loop.cmd, loop.high if high else loop.low),
                            (f"{loop.cmd}_time", now),
                        )
                    }
                )
                reached = self._wait(streamer, high=high, start=start)
                if i < _WARMUP:
                    continue
                for name, ms in reached.items():
                    latencies_ms[name].append(ms)
                spreads_ms.append(max(reached.values()) - min(reached.values()))
        for name, measured in latencies_ms.items():
            latency.check(
                self,
                f"{name}_command_to_input",
                measured,
                max_median_ms=_MAX_MEDIAN_MS,
                max_p99_ms=_MAX_P99_MS,
            )
        latency.check(
            self,
            "spread",
            spreads_ms,
            max_median_ms=_MAX_SPREAD_MEDIAN_MS,
            max_p99_ms=_MAX_SPREAD_P99_MS,
        )

    def _wait(self, streamer: Stream, *, high: bool, start: float) -> dict[str, float]:
        """Returns the milliseconds from start until the input of each loop reaches the
        level of high."""
        pending = {loop.input: loop for loop in _LOOPS}
        reached: dict[str, float] = {}
        deadline = start + _TIMEOUT_S
        while pending and (remaining := deadline - time.perf_counter()) > 0:
            frame = streamer.read(timeout=sy.TimeSpan.from_seconds(remaining))
            if frame is None:
                continue
            arrived = time.perf_counter()
            for name, loop in list(pending.items()):
                if name not in frame or len(frame[name]) == 0:
                    continue
                if (frame[name].to_numpy()[-1] > loop.threshold) == high:
                    reached[loop.name] = (arrived - start) * 1000
                    del pending[name]
        if pending:
            level = "high" if high else "low"
            self.fail(f"{list(pending)} did not go {level} in {_TIMEOUT_S} s")
        return reached

    def teardown(self) -> None:
        try:
            # The Core keeps the channels of a running task from being deleted.
            for tsk in self._tasks:
                with self._try_to(f"stop {tsk.name}"):
                    tsk.stop(timeout=START_TIMEOUT)
            with self._try_to("delete the tasks of the loops"):
                if self._tasks:
                    self.client.tasks.delete([tsk.key for tsk in self._tasks])
            with self._try_to("delete the channels of the loops"):
                names = [
                    f"hitl_{loop.name}_loop_{kind}"
                    for loop in _LOOPS
                    for kind in ("in", "cmd", "state")
                ]
                found = self.client.channels.retrieve(names)
                delete_channels(self.client, [ch.key for ch in found])
        finally:
            super().teardown()
