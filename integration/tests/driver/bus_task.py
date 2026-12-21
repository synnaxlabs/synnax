#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Cases of the bus integrations: serial, TCP, UDP, and CAN."""

from abc import abstractmethod
from collections.abc import Callable
from typing import Unpack, override

import synnax as sy
from framework.test_case import Config
from tests.driver.simulator_case import SimulatorCase
from tests.driver.task import (
    ConnectionEditCase,
    ReadTask,
    Task,
    WriteTaskCase,
    create_channel,
    create_index,
)

READING = ("temperature", "pressure")
"""The names of the fields that a read case reads."""
SETPOINTS: list[list[float]] = [[12.5], [37.25]]
"""The setpoint of each round of commands of a write case."""
SETPOINT_LINES = ["SET,12.5", "SET,37.25"]
"""The lines that the Driver sends for SETPOINTS: the prefix "SET" and the shortest
decimal text of each value."""


def wait_for_lines(
    received: Callable[[], list[str]],
    lines: list[str],
    *,
    since: int,
    timeout: sy.TimeSpan,
) -> int:
    """Wait until the lines that a simulator received after the first since end with
    lines. A retried round sends its lines again before them.

    :param received: Returns the lines that the simulator has received, oldest first.
    :returns: The number of lines received after since.
    :raises AssertionError: If the lines do not arrive within timeout.
    """

    def written() -> list[str] | None:
        new = received()[since:]
        return new if new[-len(lines) :] == lines else None

    new = sy.poll(written, timeout=timeout, interval=0.1)
    if new is None:
        raise AssertionError(
            f"the simulator got {received()[since:]}, not {lines} at the end"
        )
    return len(new)


class BusReadCase[ReadTaskT: ReadTask](SimulatorCase, ConnectionEditCase[ReadTaskT]):
    """Base class for cases that read the reading that a bus simulator sends at
    SAMPLE_RATE: a temperature and a pressure, stamped when the reading arrives. By
    default the reading is a line, such as "21.500,101.300"."""

    EVENT_DRIVEN = True
    SAMPLE_RATE = 10 * sy.Rate.HZ
    TASK_DURATION = 3 * sy.TimeSpan.SECOND
    channel_prefix: str
    """The start of the names of the channels of the case."""

    def __init__(self, **kwargs: Unpack[Config]) -> None:
        super().__init__(**kwargs)
        self._channels: list[int] = []

    @abstractmethod
    def task(self, *, name: str, entries: list[sy.bus.ReadEntry]) -> ReadTaskT:
        """Return the read task named name that reads entries from the device of the
        simulator."""

    def icd(self, name: str) -> sy.ICD:
        """Return the ICD named name of the reading: one message with the fields of
        READING."""
        fields: list[sy.icd.TextField] = [
            sy.icd.DelimitedTextField(name="temperature", position=0),
            sy.icd.DelimitedTextField(name="pressure", position=1),
        ]
        message = sy.icd.Message(
            name="reading", payload=sy.icd.TextPayload(fields=fields)
        )
        return sy.ICD(name=name, messages=[message], framing=sy.icd.DelimitedFraming())

    def create_indexes(self) -> list[int]:
        """Return the index of the temperature channel and the index of the pressure
        channel. By default they share one."""
        return [create_index(self.client, f"{self.channel_prefix}_time").key] * 2

    @override
    def create_task(self) -> ReadTaskT:
        self._channels = [
            create_channel(
                self.client,
                name=f"{self.channel_prefix}_{name}",
                data_type=sy.DataType.FLOAT64,
                index=index,
            )
            for name, index in zip(READING, self.create_indexes(), strict=True)
        ]
        ic = self.client.icds.create(self.icd(self.device_name))
        self.track_test_icds([ic])
        message = ic.messages[0]
        fields = {f.name: f.key for f in message.payload.fields}
        bindings = [
            sy.icd.ReadBinding(field=fields[name], channel=ch)
            for name, ch in zip(READING, self._channels, strict=True)
        ]
        return self.task(
            name=self.task_name,
            entries=[
                sy.bus.ReadEntry(
                    icd=ic.key,
                    messages=[
                        sy.icd.ReadMessage(message=message.key, bindings=bindings)
                    ],
                )
            ],
        )

    def _channel_keys(self, task: ReadTaskT) -> list[int]:
        return self._channels


class BusWriteCase[TaskT: Task](SimulatorCase, WriteTaskCase[TaskT]):
    """Base class for cases that send a setpoint to a bus simulator for each command.
    By default the setpoint is a line, such as "SET,37.25"."""

    command_values: list[list[float]] | None = SETPOINTS
    channel_prefix: str
    """The start of the names of the channels of the case."""

    def __init__(self, **kwargs: Unpack[Config]) -> None:
        super().__init__(**kwargs)
        self._channels: list[int] = []
        self._checked = 0

    @abstractmethod
    def task(self, *, name: str, targets: list[sy.bus.WriteTarget]) -> TaskT:
        """Return the write task named name that sends targets to the device of the
        simulator."""

    @abstractmethod
    def received(self) -> list[str]:
        """Return the lines that the simulator has received, oldest first."""

    def icd(self, name: str) -> sy.ICD:
        """Return the ICD named name of the setpoint: one message with one field."""
        field = sy.icd.DelimitedTextField(name="setpoint", position=1)
        return sy.ICD(
            name=name,
            messages=[
                sy.icd.Message(
                    name="setpoint",
                    payload=sy.icd.TextPayload(prefix="SET", fields=[field]),
                )
            ],
            framing=sy.icd.DelimitedFraming(),
        )

    def line(self, value: float) -> str:
        """Return the line that the simulator records for the setpoint value: the
        prefix "SET" and the shortest decimal text of value."""
        return f"SET,{value}"

    @override
    def create_task(self) -> TaskT:
        idx = create_index(self.client, f"{self.channel_prefix}_cmd_time")
        cmd = create_channel(
            self.client,
            name=f"{self.channel_prefix}_setpoint_cmd",
            data_type=sy.DataType.FLOAT64,
            index=idx.key,
        )
        self._channels = [cmd]
        ic = self.client.icds.create(self.icd(self.device_name))
        self.track_test_icds([ic])
        message = ic.messages[0]
        field = message.payload.fields[0]
        return self.task(
            name=self.task_name,
            targets=[
                sy.bus.WriteTarget(
                    icd=ic.key,
                    message=sy.icd.WriteMessage(
                        message=message.key,
                        bindings=[
                            sy.icd.ChannelWriteBinding(field=field.key, channel=cmd)
                        ],
                    ),
                )
            ],
        )

    def _channel_keys(self, task: TaskT) -> list[int]:
        return self._channels

    def assert_written(self) -> None:
        """Check that the lines since the last check end with the lines of
        command_values."""
        assert self.command_values is not None
        self._checked += wait_for_lines(
            self.received,
            [self.line(v) for values in self.command_values for v in values],
            since=self._checked,
            timeout=self.COMMAND_TIMEOUT,
        )

    def test_reconfigure_name(self) -> None:
        # New values, so a line of the first round that comes late cannot pass.
        self.command_values = [[62.5], [87.75]]
        super().test_reconfigure_name()
