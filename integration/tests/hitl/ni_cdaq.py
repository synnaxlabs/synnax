#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""NI task tests on the real cDAQ-9185 (SY2) of the HITL station.

Slot | Alias   | Module
-----|---------|------------------------------------------
1    | SY2Mod1 | NI 9375, 16 DI on port 0, 16 DO on port 1
2    | SY2Mod2 | NI 9211, 4 thermocouple inputs

DO0 switches a heater through a solid state relay, and DO1 to DO3 switch the green,
yellow, and red lamps of a stack light. DI0 to DI3 read DO0 to DO3 back. TC0 is on the
heater, and TC1 is in room air.
"""

from collections.abc import Sequence

import synnax as sy
from tests.driver.ni_task import (
    NIAnalogReadTaskCase,
    NIDigitalReadTaskCase,
    NIDigitalWriteTaskCase,
)
from tests.driver.task import create_channel, create_index, send_and_verify_commands
from tests.hitl import temperature
from tests.hitl.loopback import open_loopback, run_loopback
from x import spatial

LOCATION = "SY2Mod1"
"""The NI MAX alias of the NI 9375 in slot 1 of the cDAQ-9185."""
TC_LOCATION = "SY2Mod2"
"""The NI MAX alias of the NI 9211 in slot 2 of the cDAQ-9185."""
_LINES = range(4)
# Each output turns on alone, so a swap of two lines in either task fails the test.
_LEVELS = [(1, 0, 0, 0), (0, 1, 0, 0), (0, 0, 1, 0), (0, 0, 0, 1), (0, 0, 0, 0)]
# Only a frame that reads one level from start to end matches it.
_LEVEL_TOLERANCE = 0.01
# The heater levels off near 70 °C.
_HEATER_C = (10.0, 90.0)
_HEAT_RISE_C = 5.0
_HEAT_TIMEOUT = 60 * sy.TimeSpan.SECOND
_OFF_TIMEOUT = 5 * sy.TimeSpan.SECOND


def _create_outputs(
    client: sy.Synnax, device: sy.ni.device.Device, lines: Sequence[int]
) -> list[sy.ni.DOChannel]:
    cmd_idx = create_index(client, "hitl_cdaq_do_cmd_time")
    state_idx = create_index(client, "hitl_cdaq_do_state_time")
    return [
        sy.ni.DOChannel(
            device=device.key,
            cmd_channel=create_channel(
                client,
                name=f"hitl_cdaq_do_cmd_{line}",
                data_type=sy.DataType.UINT8,
                index=cmd_idx.key,
            ),
            state_channel=create_channel(
                client,
                name=f"hitl_cdaq_do_state_{line}",
                data_type=sy.DataType.UINT8,
                index=state_idx.key,
            ),
            port=1,
            line=line,
        )
        for line in lines
    ]


class CDAQDigitalRead(NIDigitalReadTaskCase):
    """Read four digital inputs of the NI 9375."""

    task_name = "HITL cDAQ Digital Read"
    device_locations = [LOCATION]
    simulated = False
    # Digital reads are software timed, and an Ethernet chassis answers each sample
    # over the network, so 1 kHz is out of reach.
    SAMPLE_RATE = 100 * sy.Rate.HZ
    STREAM_RATE = 25 * sy.Rate.HZ

    @staticmethod
    def create_channels(
        client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
    ) -> list[sy.ni.DIChannel]:
        idx = create_index(client, "hitl_cdaq_di_time")
        return [
            sy.ni.DIChannel(
                device=devices[LOCATION].key,
                port=0,
                line=line,
                channel=create_channel(
                    client,
                    name=f"hitl_cdaq_di_{line}",
                    data_type=sy.DataType.UINT8,
                    index=idx.key,
                ),
            )
            for line in _LINES
        ]


class CDAQDigitalWrite(NIDigitalWriteTaskCase):
    """Write four digital outputs of the NI 9375."""

    task_name = "HITL cDAQ Digital Write"
    device_locations = [LOCATION]
    simulated = False
    command_values: list[list[float]] | None = [[1, 0, 1, 0], [0, 1, 0, 1]]

    @staticmethod
    def create_channels(
        client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
    ) -> list[sy.ni.DOChannel]:
        return _create_outputs(client, devices[LOCATION], _LINES)

    def teardown(self) -> None:
        # The Driver leaves NI outputs as they are when a task stops, so the last round
        # of commands, or a failed one, would leave the heater or a lamp on.
        if self.tsk is not None:
            with (
                self._try_to("turn DO0 to DO3 off"),
                self.tsk.run(timeout=self.COMMAND_TIMEOUT),
            ):
                send_and_verify_commands(
                    self.client,
                    cmd_keys=self._channel_keys(self.tsk),
                    writer_name=f"{self.task_name}_off_writer",
                    command_values=[[0] * len(_LINES)],
                    state_keys=self._state_keys(self.tsk),
                )
        super().teardown()


class CDAQDigitalLoopback(CDAQDigitalRead):
    """Turns on each of DO0 to DO3 alone, then all off, and checks that DI0 to DI3 read
    each level."""

    task_name = "HITL cDAQ Digital Loopback"

    def run(self) -> None:
        assert self.tsk is not None
        outputs = _create_outputs(self.client, self.device, _LINES)
        write = sy.ni.DigitalWriteTask(
            name="HITL cDAQ Digital Loopback Write",
            state_rate=10 * sy.Rate.HZ,
            channels=outputs,
        )
        run_loopback(
            self,
            write,
            outputs,
            inputs=self._channel_keys(self.tsk),
            levels=_LEVELS,
            tolerance=_LEVEL_TOLERANCE,
            input_name="DI0 to DI3",
            output_name="DO0 to DO3",
        )


class CDAQThermocoupleRead(NIAnalogReadTaskCase):
    """Reads TC0 and TC1 of the NI 9211. TC1 must read a room temperature."""

    task_name = "HITL cDAQ Thermocouple Read"
    device_locations = [TC_LOCATION]
    simulated = False
    # With two thermocouples, the NI 9211 makes about four new readings a second. A
    # faster rate repeats readings.
    SAMPLE_RATE = 2 * sy.Rate.HZ
    STREAM_RATE = 1 * sy.Rate.HZ

    @staticmethod
    def create_channels(
        client: sy.Synnax, devices: dict[str, sy.ni.device.Device]
    ) -> list[sy.ni.AIChannel]:
        idx = create_index(client, "hitl_cdaq_tc_time")
        return [
            sy.ni.AIThermocoupleChannel(
                device=devices[TC_LOCATION].key,
                port=port,
                channel=create_channel(
                    client,
                    name=f"hitl_cdaq_tc_{port}",
                    data_type=sy.DataType.FLOAT32,
                    index=idx.key,
                ),
                thermocouple_type="K",
                range=spatial.ClosedBounds(lower=0, upper=100),
            )
            for port in range(2)
        ]

    def run(self) -> None:
        assert self.tsk is not None
        tc0, tc1 = self._channel_keys(self.tsk)
        temperature.check(
            self,
            [
                temperature.Probe(key=tc0, name="TC0", bounds=_HEATER_C),
                temperature.Probe(key=tc1, name="TC1", bounds=temperature.ROOM_C),
            ],
        )


class CDAQHeater(CDAQThermocoupleRead):
    """Turns on the heater with DO0, and checks that TC0 rises. Then turns the heater
    off, and checks that the NI 9375 reports DO0 off."""

    task_name = "HITL cDAQ Heater"
    device_locations = [TC_LOCATION, LOCATION]

    def run(self) -> None:
        assert self.tsk is not None
        tc0 = self._channel_keys(self.tsk)[0]
        heater = _create_outputs(self.client, self.devices[LOCATION], [0])
        state = heater[0].state_channel
        write = sy.ni.DigitalWriteTask(
            name="HITL cDAQ Heater Write",
            state_rate=10 * sy.Rate.HZ,
            channels=heater,
        )
        with open_loopback(
            self.client, self.tsk, write, heater, [tc0, state], self.COMMAND_TIMEOUT
        ) as (streamer, command):
            try:
                command([1])
                self._wait_for_rise(streamer, tc0)
            finally:
                command([0])
                self._wait_for_off(streamer, state)

    def _wait_for_rise(self, streamer: sy.Streamer, tc0: int) -> None:
        first: float | None = None
        last: float | None = None
        timer = sy.Timer()
        while timer.elapsed() < _HEAT_TIMEOUT:
            frame = streamer.read(timeout=_HEAT_TIMEOUT)
            if frame is None or len(frame[tc0]) == 0:
                continue
            readings = frame[tc0].to_numpy()
            if first is None:
                first = float(readings[0])
            last = float(readings[-1])
            if last - first >= _HEAT_RISE_C:
                self.log(f"TC0 rose from {first} °C to {last} °C")
                return
        self.fail(f"TC0 went from {first} °C to {last} °C in {_HEAT_TIMEOUT}")

    def _wait_for_off(self, streamer: sy.Streamer, state: int) -> None:
        timer = sy.Timer()
        while timer.elapsed() < _OFF_TIMEOUT:
            frame = streamer.read(timeout=_OFF_TIMEOUT)
            if frame is None or len(frame[state]) == 0:
                continue
            if frame[state].to_numpy()[-1] == 0:
                return
        self.fail(f"DO0 did not report the heater off in {_OFF_TIMEOUT}")
