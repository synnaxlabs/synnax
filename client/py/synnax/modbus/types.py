#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence
from typing import Literal, get_args, override

from freighter import UnaryClient
from synnax import task
from synnax.exceptions import ValidationError
from synnax.modbus import bindings, server
from synnax.modbus.types_gen import (
    ReadChannel,
    ReadConfig,
    WriteChannel,
    WriteConfig,
)
from synnax.telem import CrudeRate, Rate

# Device identifiers - must match Console expectations
MAKE = "Modbus"
MODEL = "Modbus"

# The rates libmodbus sets on Linux, macOS, and Windows. The Driver and the Console
# accept the same list.
_BaudRate = Literal[1200, 2400, 4800, 9600, 19200, 38400, 57600, 115200, 230400]
_BAUD_RATES: tuple[int, ...] = get_args(_BaudRate)


class ReadTask(
    task.StarterStopperMixin, task.JSONConfigMixin[ReadConfig], task.Protocol
):
    """A read task for sampling data from a Modbus server and writing the data to a
    Synnax cluster. For detailed information on configuring and operating a Modbus read
    task, see https://docs.synnaxlabs.com/reference/hardware/modbus/read-task

    :param device: The key of the Modbus server to read from.
    :param name: A human-readable name for the task.
    :param sample_rate: The rate at which to sample data from the Modbus server.
    :param stream_rate: The rate at which acquired data will be streamed to the Synnax
        cluster.
    :param data_saving_disabled: Whether to only stream data for real-time consumption
        instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically when it is created.
    :param channels: The input channels to acquire data from (ReadChannel variants:
        CoilReadChannel, DiscreteInputReadChannel, HoldingRegisterReadChannel,
        InputRegisterReadChannel, HoldingRegisterStringReadChannel,
        InputRegisterStringReadChannel, HoldingRegisterBitReadChannel,
        InputRegisterBitReadChannel).
    """

    TYPE = "modbus_read"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: server.Key | None = None,
        name: str = "",
        sample_rate: CrudeRate = 10,
        stream_rate: CrudeRate = 5,
        data_saving_disabled: bool = False,
        auto_start: bool = False,
        channels: Sequence[ReadChannel] | None = None,
    ) -> None:
        if internal is not None:
            self._internal = internal
            self.config = ReadConfig.model_validate(internal.config)
            return
        self._internal = task.Task(name=name, type=self.TYPE)
        self.config = ReadConfig(
            device=device,
            sample_rate=Rate(sample_rate),
            stream_rate=Rate(stream_rate),
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
            channels=list(channels) if channels is not None else [],
        )
        task.assign_keys(self.config.channels)

    @override
    def write_bindings(self, client: UnaryClient) -> None:
        """Binds the read channels of the task to their values on the server.

        :raises ValidationError: If the task has no server.
        """
        if self.config.device is None:
            raise ValidationError("Select a server for the task")
        bindings.write(client, self.config.device, reads=self.config.channels)


class WriteTask(
    task.StarterStopperMixin, task.JSONConfigMixin[WriteConfig], task.Protocol
):
    """A write task for sending commands to a Modbus server. For detailed
    information on configuring and operating a Modbus write task, see
    https://docs.synnaxlabs.com/reference/hardware/modbus/write-task

    :param device: The key of the Modbus server to write to.
    :param name: A human-readable name for the task.
    :param auto_start: Whether to start the task automatically when it is created.
    :param channels: The output channels to write to (WriteChannel variants:
        CoilWriteChannel, HoldingRegisterWriteChannel,
        HoldingRegisterBitWriteChannel).
    """

    TYPE = "modbus_write"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: server.Key | None = None,
        name: str = "",
        auto_start: bool = False,
        channels: Sequence[WriteChannel] | None = None,
    ) -> None:
        if internal is not None:
            self._internal = internal
            self.config = WriteConfig.model_validate(internal.config)
            return
        self._internal = task.Task(name=name, type=self.TYPE)
        self.config = WriteConfig(
            device=device,
            auto_start=auto_start,
            channels=list(channels) if channels is not None else [],
        )
        task.assign_keys(self.config.channels)

    @override
    def write_bindings(self, client: UnaryClient) -> None:
        """Binds the command channels of the task to their values on the server.

        :raises ValidationError: If the task has no server.
        """
        if self.config.device is None:
            raise ValidationError("Select a server for the task")
        bindings.write(client, self.config.device, writes=self.config.channels)
