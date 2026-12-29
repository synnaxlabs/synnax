#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence
from typing import Literal, override

from freighter import UnaryClient
from synnax import task
from synnax.opcua import bindings, server
from synnax.opcua.types_gen import (
    ArraySampling,
    ReadChannel,
    ReadConfig,
    Sampling,
    TimeNode,
    UnarySampling,
    WriteChannel,
    WriteConfig,
)
from synnax.telem import CrudeRate

SecurityMode = Literal["None", "Sign", "SignAndEncrypt"]

SecurityPolicy = Literal[
    "None",
    "Basic128Rsa15",
    "Basic256",
    "Basic256Sha256",
    "Aes128_Sha256_RsaOaep",
    "Aes256_Sha256_RsaPss",
]


class ReadTask(
    task.StarterStopperMixin,
    task.TareMixin,
    task.JSONConfigMixin[ReadConfig],
    task.Protocol,
):
    """A read task for sampling data from an OPC UA server and writing the data to a
    Synnax cluster. For detailed information on configuring and operating an OPC UA
    read task, see https://docs.synnaxlabs.com/reference/hardware/opc-ua/read-task

    :param device: The key of the OPC UA server to read from.
    :param name: A human-readable name for the task.
    :param sample_rate: The rate at which to sample data from the OPC UA server.
        Defaults to 50 Hz, or to the stream rate when that is higher.
    :param stream_rate: The rate at which acquired data will be streamed to the Synnax
        cluster. Only relevant in unary sampling.
        Must be at most the sample rate. Defaults to 25 Hz, or to the sample rate when
        that is lower.
    :param data_saving_disabled: Whether to only stream data for real-time consumption
        instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically when it is created.
    :param sampling: How the task samples each node. Unary sampling reads one sample
        per node at the sample rate. Array sampling reads an array of samples from each
        node on each read.
    :param channels: The OPC UA nodes to read from and the Synnax channels to write
        their data to.
    :param nan_fill_enabled: Whether to write NaN for a bad value of a float channel.
        When False, a bad value skips the sample for every channel of its read.
    :param time: The node whose value gives the time of each read. When None, the
        Driver times each read by its own clock.
    """

    TYPE = "opc_read"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: server.Key | None = None,
        name: str = "",
        sample_rate: CrudeRate | None = None,
        stream_rate: CrudeRate | None = None,
        data_saving_disabled: bool = False,
        auto_start: bool = False,
        sampling: Sampling | None = None,
        channels: Sequence[ReadChannel] | None = None,
        nan_fill_enabled: bool = False,
        time: TimeNode | None = None,
    ) -> None:
        if self._wrap(internal, name, ReadConfig):
            return
        self.config = ReadConfig(
            device=device,
            **task.given_rates(sample_rate, stream_rate),
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
            sampling=sampling if sampling is not None else UnarySampling(),
            channels=list(channels) if channels is not None else [],
            nan_fill_enabled=nan_fill_enabled,
            time=time,
        )
        task.assign_keys(self.config.channels)

    @override
    def _validate_save(self) -> None:
        # Array sampling does not use the stream rate.
        if not isinstance(self.config.sampling, ArraySampling):
            super()._validate_save()

    @override
    def write_bindings(self, client: UnaryClient) -> None:
        if self.config.device is not None:
            bindings.write(client, self.config.device, reads=self.config.channels)


class WriteTask(
    task.StarterStopperMixin, task.JSONConfigMixin[WriteConfig], task.Protocol
):
    """A write task for sending commands to an OPC UA server. For detailed information
    on configuring and operating an OPC UA write task, see
    https://docs.synnaxlabs.com/reference/hardware/opc-ua/write-task

    :param device: The key of the OPC UA server to write to.
    :param name: A human-readable name for the task.
    :param auto_start: Whether to start the task automatically when it is created.
    :param channels: The OPC UA nodes to write to and the Synnax channels to read
        command values from.
    """

    TYPE = "opc_write"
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
        if self.config.device is not None:
            bindings.write(client, self.config.device, writes=self.config.channels)


MAKE = "opc"
MODEL = "OPC UA"
