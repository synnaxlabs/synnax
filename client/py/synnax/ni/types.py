#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from abc import abstractmethod
from collections.abc import Sequence
from typing import Protocol, override

from pydantic import BaseModel

from synnax import task
from synnax.exceptions import ValidationError
from synnax.ni.types_gen import (
    AIChannel,
    AnalogReadConfig,
    AnalogWriteConfig,
    AOChannel,
    CIChannel,
    CounterReadConfig,
    DIChannel,
    DigitalReadConfig,
    DigitalWriteConfig,
    DOChannel,
)
from synnax.telem import CrudeRate, Rate

# Device identifiers - must match Console expectations
MAKE = "NI"


def _refuse_task_device(device_key: object) -> None:
    if device_key is not None:
        raise ValidationError(
            "The device argument of this task is removed. Set device on each channel."
        )


class _Keyed(Protocol):
    key: str


class _ReadTask[C: BaseModel, Ch: _Keyed](
    task.StarterStopperMixin, task.JSONConfigMixin[C], task.Protocol
):
    """The base of an NI read task. A subclass sets ``TYPE``, ``_config_t``, its
    config type, and ``_channels``, and documents the parameters.
    """

    _config_t: type[C]
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: object = None,
        name: str = "",
        sample_rate: CrudeRate | None = None,
        stream_rate: CrudeRate | None = None,
        data_saving_disabled: bool = False,
        auto_start: bool = False,
        channels: Sequence[Ch] | None = None,
    ) -> None:
        if self._wrap(internal, name, self._config_t):
            return
        _refuse_task_device(device)
        self.config = self._config_t(
            **task.given_rates(sample_rate, stream_rate),
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
            channels=list(channels) if channels is not None else [],
        )
        task.assign_keys(self._channels())

    @abstractmethod
    def _channels(self) -> Sequence[Ch]:
        """Returns the channels of the validated config."""
        ...


class _WriteTask[C: BaseModel, Ch: _Keyed](
    task.StarterStopperMixin, task.JSONConfigMixin[C], task.Protocol
):
    """The base of an NI write task. A subclass sets ``TYPE``, ``_config_t``, its
    config type, and ``_channels``, and documents the parameters.
    """

    _config_t: type[C]
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: object = None,
        name: str = "",
        state_rate: CrudeRate = 10,
        execution_rate: CrudeRate = 0,
        data_saving_disabled: bool = False,
        auto_start: bool = False,
        channels: Sequence[Ch] | None = None,
    ) -> None:
        if self._wrap(internal, name, self._config_t):
            return
        _refuse_task_device(device)
        self.config = self._config_t(
            state_rate=Rate(state_rate),
            execution_rate=Rate(execution_rate),
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
            channels=list(channels) if channels is not None else [],
        )
        task.assign_keys(self._channels())

    @abstractmethod
    def _channels(self) -> Sequence[Ch]:
        """Returns the channels of the validated config."""
        ...


class AnalogReadTask(task.TareMixin, _ReadTask[AnalogReadConfig, AIChannel]):
    """A task for reading analog data from NI devices and writing them to a Synnax
    cluster. For detailed information on configuring and operating an analog read
    task, see https://docs.synnaxlabs.com/reference/hardware/ni/analog-read-task

    :param device: Removed. Set ``device`` on each channel instead.
    :param name: A human-readable name for the task.
    :param sample_rate: The rate at which to sample data from the NI device.
        Defaults to 10 Hz, or to the stream rate when that is higher.
    :param stream_rate: The rate at which acquired data will be streamed to the Synnax
        cluster.
        Must be at most the sample rate. Defaults to 5 Hz, or to the sample rate when
        that is lower.
    :param data_saving_disabled: Whether to only stream data for real-time consumption
        instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically when it is created.
    :param channels: The analog input channels to acquire data from (AIChannel
        variants).
    """

    TYPE = "ni_analog_read"
    _config_t = AnalogReadConfig

    @override
    def _channels(self) -> list[AIChannel]:
        return self.config.channels


class AnalogWriteTask(_WriteTask[AnalogWriteConfig, AOChannel]):
    """A task for writing analog output data to NI devices. For detailed information
    on configuring and operating an analog write task, see
    https://docs.synnaxlabs.com/reference/hardware/ni/analog-write-task

    :param device: Removed. Set ``device`` on each channel instead.
    :param name: A human-readable name for the task.
    :param state_rate: The rate at which to write task channel states to the Synnax
        cluster.
    :param execution_rate: The rate of the hardware clock that applies commands to the
        outputs. 0 writes each command at once, with no clock.
    :param data_saving_disabled: Whether to only stream state data for real-time
        consumption instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically when it is created.
    :param channels: The analog output channels to write to (AOChannel variants).
    """

    TYPE = "ni_analog_write"
    _config_t = AnalogWriteConfig

    @override
    def _channels(self) -> list[AOChannel]:
        return self.config.channels


class CounterReadTask(task.TareMixin, _ReadTask[CounterReadConfig, CIChannel]):
    """A task for reading counter data from NI devices and writing them to a Synnax
    cluster. For detailed information on configuring and operating a counter read
    task, see https://docs.synnaxlabs.com/reference/hardware/ni/counter-read-task

    :param device: Removed. Set ``device`` on each channel instead.
    :param name: A human-readable name for the task.
    :param sample_rate: The rate at which to sample data from the NI device.
        Defaults to 10 Hz, or to the stream rate when that is higher.
    :param stream_rate: The rate at which acquired data will be streamed to the Synnax
        cluster.
        Must be at most the sample rate. Defaults to 5 Hz, or to the sample rate when
        that is lower.
    :param data_saving_disabled: Whether to only stream data for real-time consumption
        instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically when it is created.
    :param channels: The counter input channels to acquire data from (CIChannel
        variants).
    """

    TYPE = "ni_counter_read"
    _config_t = CounterReadConfig

    @override
    def _channels(self) -> list[CIChannel]:
        return self.config.channels


class DigitalReadTask(_ReadTask[DigitalReadConfig, DIChannel]):
    """A task for reading digital data from NI devices and writing them to a Synnax
    cluster. For detailed information on configuring and operating a digital read
    task, see https://docs.synnaxlabs.com/reference/hardware/ni/digital-read-task

    :param device: Removed. Set ``device`` on each channel instead.
    :param name: A human-readable name for the task.
    :param sample_rate: The rate at which to sample data from the NI device.
        Defaults to 10 Hz, or to the stream rate when that is higher.
    :param stream_rate: The rate at which acquired data will be streamed to the Synnax
        cluster.
        Must be at most the sample rate. Defaults to 5 Hz, or to the sample rate when
        that is lower.
    :param data_saving_disabled: Whether to only stream data for real-time consumption
        instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically when it is created.
    :param channels: The digital input channels to acquire data from.
    """

    TYPE = "ni_digital_read"
    _config_t = DigitalReadConfig

    @override
    def _channels(self) -> list[DIChannel]:
        return self.config.channels


class DigitalWriteTask(_WriteTask[DigitalWriteConfig, DOChannel]):
    """A task for writing digital output data to NI devices. For detailed information
    on configuring and operating a digital write task, see
    https://docs.synnaxlabs.com/reference/hardware/ni/digital-write-task

    :param device: Removed. Set ``device`` on each channel instead.
    :param name: A human-readable name for the task.
    :param state_rate: The rate at which to write task channel states to the Synnax
        cluster.
    :param execution_rate: The rate of the hardware clock that applies commands to the
        outputs. 0 writes each command at once, with no clock.
    :param data_saving_disabled: Whether to only stream state data for real-time
        consumption instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically when it is created.
    :param channels: The digital output channels to write to.
    """

    TYPE = "ni_digital_write"
    _config_t = DigitalWriteConfig

    @override
    def _channels(self) -> list[DOChannel]:
        return self.config.channels
