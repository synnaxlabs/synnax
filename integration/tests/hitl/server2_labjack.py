#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""LabJack task tests on the T7 of server-2, on USB, run by the Linux Driver.

Port         | Wiring
-------------|------------------------------------------------------------
DAC0         | AIN0
FIO0         | FIO1
AIN15        | Ground, inside the T7.
AIN1 to AIN3 | Nothing. A floating input drifts, so no case checks its level.
FIO4 to FIO7 | Nothing. A pull-up holds a floating line at 1.
"""

from collections.abc import Callable

import synnax as sy
from tests.driver.task import create_channel, create_index, delete_channels
from tests.hitl.labjack import (
    LabJackAnalogLoopback,
    LabJackAnalogRead,
    LabJackAnalogWrite,
    LabJackDigitalRead,
    LabJackDigitalWrite,
)
from tests.hitl.remote_driver import RemoteDriverCase
from tests.hitl.server2_case import Server2

T7_SERIAL = 470037383
"""The serial number of the T7, which the Driver matches its device by."""

# Each value differs from the one before it, and the first from the 1 that the pull-up
# of a floating FIO1 reads, so FIO1 reads a value only after FIO0 really changes.
_DIGITAL_VALUES = [0, 1, 0]
_VALUE_TIMEOUT = 5 * sy.TimeSpan.SECOND


class Server2LabJack(Server2):
    """The Linux Driver on server-2, with only the LabJack integration."""

    start_args = "--enable-integrations labjack"


class _T7(RemoteDriverCase[Server2LabJack]):
    """Runs the Linux Driver of server-2 for a case on its T7."""

    machine = Server2LabJack
    serial = T7_SERIAL
    prefix = "hitl_t7"
    # A floating input of the T7 can read any level, so the inputs other than AIN0 are
    # the ground of AIN15.
    analog_inputs: tuple[int, ...] = (0, 15)


class T7AnalogRead(_T7, LabJackAnalogRead):
    """Streams AIN0 and the grounded AIN15 of the T7."""

    task_name = "HITL T7 Analog Read"


class T7AnalogLoopback(_T7, LabJackAnalogLoopback):
    """Writes levels to DAC0, and checks that AIN0 reads each one and that AIN15 does
    not."""

    task_name = "HITL T7 Analog Loopback"


class T7AnalogWrite(_T7, LabJackAnalogWrite):
    """Writes voltage to both outputs of the T7."""

    task_name = "HITL T7 Analog Write"


class T7DigitalRead(_T7, LabJackDigitalRead):
    """Streams two floating digital inputs of the T7, which must read 1."""

    task_name = "HITL T7 Digital Read"


class T7DigitalWrite(_T7, LabJackDigitalWrite):
    """Writes two digital outputs of the T7."""

    task_name = "HITL T7 Digital Write"


class T7DigitalLoopback(_T7, LabJackDigitalRead):
    """Writes values to FIO0, and checks that FIO1 reads each one."""

    task_name = "HITL T7 Digital Loopback"

    @classmethod
    def create_channels(cls, client: sy.Synnax) -> list[sy.labjack.ReadChannel]:
        idx = create_index(client, f"{cls.prefix}_dio_loopback_in_time")
        return [
            sy.labjack.DigitalReadChannel(
                port="FIO1",
                channel=create_channel(
                    client,
                    name=f"{cls.prefix}_dio_loopback_in",
                    data_type=sy.DataType.UINT8,
                    index=idx.key,
                ),
            )
        ]

    def run(self) -> None:
        assert self.tsk is not None
        [input_key] = self._channel_keys(self.tsk)
        cmd_idx = create_index(self.client, f"{self.prefix}_dio_loopback_cmd_time")
        state_idx = create_index(self.client, f"{self.prefix}_dio_loopback_state_time")
        output = sy.labjack.DigitalWriteChannel(
            port="FIO0",
            cmd_channel=create_channel(
                self.client,
                name=f"{self.prefix}_dio_loopback_cmd",
                data_type=sy.DataType.UINT8,
                index=cmd_idx.key,
            ),
            state_channel=create_channel(
                self.client,
                name=f"{self.prefix}_dio_loopback_state",
                data_type=sy.DataType.UINT8,
                index=state_idx.key,
            ),
        )
        write = sy.labjack.WriteTask(
            name=f"{self.task_name} Write",
            device=self.tsk.config.device,
            channels=[output],
        )
        self.client.tasks.configure(write)
        try:
            with (
                self.tsk.run(timeout=self.COMMAND_TIMEOUT),
                write.run(timeout=self.COMMAND_TIMEOUT),
                self.client.open_streamer([input_key]) as streamer,
                self.client.open_writer(
                    sy.Timestamp.now(),
                    [output.cmd_channel, cmd_idx.key],
                    enable_auto_commit=True,
                ) as writer,
            ):

                def command(value: int) -> None:
                    writer.write(
                        {output.cmd_channel: value, cmd_idx.key: sy.Timestamp.now()}
                    )

                self.drive(streamer, input_key, command)
        finally:
            # The Core refuses to delete a channel that a task uses.
            self.client.tasks.delete(write.key)
            delete_channels(self.client, [output.cmd_channel, output.state_channel])

    def drive(
        self, streamer: sy.Streamer, key: int, command: Callable[[int], None]
    ) -> None:
        """Runs with both tasks started. streamer streams FIO1 under key, and command
        sets FIO0 to a value."""
        for value in _DIGITAL_VALUES:
            self.log(f"Testing: FIO0 at {value}")
            command(value)
            self._wait_for_value(streamer, key, value)

    def _wait_for_value(self, streamer: sy.Streamer, key: int, value: int) -> None:
        """Reads streamer until every sample of one frame of FIO1 is value. A frame
        that spans a change holds both values, so it never matches."""
        values: list[int] = []
        timer = sy.Timer()
        while timer.elapsed() < _VALUE_TIMEOUT:
            frame = streamer.read(timeout=_VALUE_TIMEOUT)
            if frame is None or len(frame[key]) == 0:
                continue
            values = sorted(set(frame[key].to_numpy().tolist()))
            if values == [value]:
                return
        self.fail(f"FIO1 read {values}, but must read {value}")
