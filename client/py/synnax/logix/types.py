#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence
from typing import override

from freighter import UnaryClient
from synnax import task
from synnax.exceptions import ValidationError
from synnax.logix import bindings, controller
from synnax.logix.types_gen import (
    ReadChannel,
    ReadConfig,
    WriteChannel,
    WriteConfig,
)
from synnax.telem import CrudeRate, Rate


class ReadTask(
    task.StarterStopperMixin, task.JSONConfigMixin[ReadConfig], task.Protocol
):
    """A read task for sampling the tags of an Allen-Bradley ControlLogix or
    CompactLogix controller and writing the data to a Synnax cluster. For detailed
    information on configuring and operating a read task, see
    https://docs.synnaxlabs.com/reference/hardware/allen-bradley/read-task

    :param device: The key of the Logix controller to read from.
    :param name: A human-readable name for the task.
    :param sample_rate: The rate at which to sample the tags.
    :param stream_rate: The rate at which acquired data will be streamed to the Synnax
        cluster.
    :param data_saving_disabled: Whether to only stream data for real-time consumption
        instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically when it is created.
    :param channels: The tags to read and the Synnax channels to write their data to.
    :param nan_fill_enabled: Whether to write NaN for a bad value of a float channel.
        When False, a bad value skips the sample for every channel that shares its
        index.
    """

    TYPE = "logix_read"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: controller.Key | None = None,
        name: str = "",
        sample_rate: CrudeRate = 10,
        stream_rate: CrudeRate = 5,
        data_saving_disabled: bool = False,
        auto_start: bool = False,
        channels: Sequence[ReadChannel] | None = None,
        nan_fill_enabled: bool = False,
    ) -> None:
        if self._wrap(internal, name, ReadConfig):
            return
        self.config = ReadConfig(
            device=device,
            sample_rate=Rate(sample_rate),
            stream_rate=Rate(stream_rate),
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
            channels=list(channels) if channels is not None else [],
            nan_fill_enabled=nan_fill_enabled,
        )
        task.assign_keys(self.config.channels)

    @override
    def write_bindings(self, client: UnaryClient) -> None:
        """Binds the read channels of the task to their tags on the controller, and
        gives each one the data type of its Synnax channel.

        :raises ValidationError: If the task has no controller.
        """
        if self.config.device is None:
            raise ValidationError("Select a controller for the task")
        bindings.write(client, self.config.device, reads=self.config.channels)
        bindings.fill_data_types(client, reads=self.config.channels)


class WriteTask(
    task.StarterStopperMixin, task.JSONConfigMixin[WriteConfig], task.Protocol
):
    """A write task for sending commands to the tags of an Allen-Bradley ControlLogix
    or CompactLogix controller. For detailed information on configuring and operating a
    write task, see
    https://docs.synnaxlabs.com/reference/hardware/allen-bradley/write-task

    :param device: The key of the Logix controller to write to.
    :param name: A human-readable name for the task.
    :param auto_start: Whether to start the task automatically when it is created.
    :param channels: The tags to write and the Synnax channels to read command values
        from.
    """

    TYPE = "logix_write"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: controller.Key | None = None,
        name: str = "",
        auto_start: bool = False,
        channels: Sequence[WriteChannel] | None = None,
    ) -> None:
        if self._wrap(internal, name, WriteConfig):
            return
        self.config = WriteConfig(
            device=device,
            auto_start=auto_start,
            channels=list(channels) if channels is not None else [],
        )
        task.assign_keys(self.config.channels)

    @override
    def write_bindings(self, client: UnaryClient) -> None:
        """Binds the command channels of the task to their tags on the controller, and
        gives each one the data type of its Synnax channel.

        :raises ValidationError: If the task has no controller.
        """
        if self.config.device is None:
            raise ValidationError("Select a controller for the task")
        bindings.write(client, self.config.device, writes=self.config.channels)
        bindings.fill_data_types(client, writes=self.config.channels)
