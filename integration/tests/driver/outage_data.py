#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re

import numpy as np
from examples.modbus import ModbusSim

import synnax as sy
from framework import resources, wait
from framework.utils import create_time_index
from tests.driver.outage_case import (
    Fault,
    OutageCase,
    at_start,
    check_gap,
    gap_bound,
    loss,
    start_loss,
)

COUNTER = "outage_counter"
MODBUS = "outage_modbus"
COPY = "outage_copy"

ARC_SOURCE = f"""
func tick() {{
    count i64 $= 0
    count = count + 1
    {COUNTER} = count
}}

interval(10ms) -> tick()
{MODBUS} -> {COPY}
"""

# The longest normal time between two samples of a channel. The Modbus task streams
# every 40 ms.
SPACING = 250 * sy.TimeSpan.MILLISECOND
# The time after the gap bound that the outage lasts, so a lost outage shows.
PAST_BOUND = 10 * sy.TimeSpan.SECOND
# The sample period of the counter and of the Modbus read.
PERIOD = 10 * sy.TimeSpan.MILLISECOND
SAMPLE_RATE = 100 * sy.Rate.HZ
STREAM_RATE = 25 * sy.Rate.HZ
# The samples of a channel in each frame of the Modbus task, and of the Arc copy.
FRAME_SAMPLES = int(SAMPLE_RATE / STREAM_RATE)
WARM_UP_SAMPLES = 100
STATUS_TIMEOUT = 30 * sy.TimeSpan.SECOND
DRAIN_TIMEOUT = 2 * sy.TimeSpan.MINUTE


def _dropped(status: sy.task.Status | None) -> int:
    """Returns the frames that a task status reports as dropped."""
    if status is None or status.message != "Dropped frames":
        return 0
    return sum(int(n) for n in re.findall(r"Dropped (\d+) frame", status.description))


def _running(status: sy.task.Status) -> bool:
    return status.details is not None and status.details.running


class _OutageData(OutageCase):
    _sim: ModbusSim | None = None

    """Data that a Driver acquires through an outage reaches the Core, less one gap at
    the start of the outage. An Arc counts at 10 ms and copies a Modbus read at 100 Hz
    from the bus."""

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.simulator(ModbusSim.device_name)}

    def setup(self) -> None:
        self.set_manual_timeout(300)
        super().setup()
        self._sim = ModbusSim(rate=50 * sy.Rate.HZ)
        self._sim.start()
        for name, data_type in (
            (COUNTER, sy.DataType.INT64),
            (MODBUS, sy.DataType.UINT8),
            (COPY, sy.DataType.UINT8),
        ):
            index = create_time_index(self.core, f"{name}_time")
            self.core.channels.create(name=name, data_type=data_type, index=index.key)

    def run(self) -> None:
        device = self.core.modbus.servers.create(
            ModbusSim.create_server(self.core, self.rack.key)
        )
        modbus = self.core.tasks.configure(
            sy.modbus.ReadTask(
                name="outage_modbus_read",
                device=device.key,
                sample_rate=SAMPLE_RATE,
                stream_rate=STREAM_RATE,
                channels=[
                    sy.modbus.InputRegisterReadChannel(
                        channel=self.core.channels.retrieve(MODBUS).key,
                        address=0,
                        data_type=sy.DataType.UINT8,
                    )
                ],
            )
        )
        arc = self.core.arcs.create(
            name="outage_data", text=sy.Text(raw=ARC_SOURCE), mode="text"
        )
        arc_task = self.core.arcs.update_task(arc.key, rack=self.rack.key)
        assert arc_task is not None
        start = sy.Timestamp.now()
        modbus.start()
        arc_task.execute_command("start")
        wait.task(
            self.core, arc_task.key, _running, since=start, timeout=STATUS_TIMEOUT
        )
        for channel in (COUNTER, MODBUS, COPY):
            wait.samples(
                self.core,
                channel,
                WARM_UP_SAMPLES,
                since=start,
                timeout=STATUS_TIMEOUT,
            )

        outage = self.outage(gap_bound(self.fault) + PAST_BOUND)
        # A sample after the outage shows that live data flows again.
        wait.samples(self.core, COUNTER, 1, since=outage.end, timeout=STATUS_TIMEOUT)
        end = sy.Timestamp.now()
        window = sy.TimeRange(start, end)

        missing: dict[str, int] = {}

        def check() -> None:
            for channel in (COUNTER, MODBUS, COPY):
                frame = self.core.read(window, [f"{channel}_time", channel])
                times = frame[f"{channel}_time"].to_numpy()
                check_gap(channel, times, outage=outage, spacing=SPACING)
                if channel != COUNTER:
                    missing[channel] = start_loss(
                        times, outage=outage, period=PERIOD, spacing=SPACING
                    )
                    continue
                steps = np.diff(frame[channel].to_numpy().astype(np.int64))
                jumps = np.flatnonzero(steps != 1)
                if len(jumps) > 1 or (
                    len(jumps) == 1
                    and not at_start(
                        sy.Timestamp(int(times[jumps[0]])), outage, SPACING
                    )
                ):
                    raise AssertionError(
                        f"{COUNTER} skips or repeats counts at {jumps.tolist()}"
                    )
                jump = int(steps[jumps[0]]) - 1 if len(jumps) else 0
                missing[channel] = loss(jump, outage=outage, period=PERIOD)

        last: AssertionError | None = None

        def complete() -> bool | None:
            nonlocal last
            try:
                check()
            except AssertionError as e:
                last = e
                return None
            return True

        if sy.poll(complete, timeout=DRAIN_TIMEOUT, interval=1) is None:
            assert last is not None
            raise last
        self.log(f"Samples missing at the outage start: {missing}")

        arc_dropped = _dropped(
            self.core.tasks.retrieve(arc_task.key, include_status=True).status
        )
        # Each dropped frame of the Arc holds a count or a frame of copied samples.
        if arc_dropped > missing[COUNTER] + missing[COPY] // FRAME_SAMPLES:
            self.fail(f"the Arc reports {arc_dropped} dropped frames, over its gap")
        modbus_dropped = _dropped(
            self.core.tasks.retrieve(modbus.key, include_status=True).status
        )
        if modbus_dropped > missing[MODBUS] // FRAME_SAMPLES:
            self.fail(f"the Modbus task reports {modbus_dropped} dropped frames")

    def teardown(self) -> None:
        try:
            if self._sim is not None:
                with self._try_to("stop the Modbus simulator"):
                    self._sim.stop()
        finally:
            super().teardown()


class OutageDataRestart(_OutageData):
    fault = Fault.RESTART


class OutageDataKill(_OutageData):
    fault = Fault.KILL


class OutageDataStall(_OutageData):
    fault = Fault.STALL
