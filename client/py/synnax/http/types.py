#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import override

from freighter import UnaryClient
from synnax import task
from synnax.http import bindings, server
from synnax.http.types_gen import (
    ReadConfig,
    ReadEndpoint,
    WriteConfig,
    WriteEndpoint,
)
from synnax.telem import CrudeRate, Rate


class ReadTask(
    task.StarterStopperMixin, task.JSONConfigMixin[ReadConfig], task.Protocol
):
    """A read task for polling HTTP endpoints and writing data to Synnax.

    :param device: The key of the HTTP server to read from.
    :param name: A human-readable name for the task.
    :param rate: The polling rate in Hz.
    :param data_saving_disabled: Whether to only stream data for real-time consumption
        instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically.
    :param endpoints: The endpoints to poll.
    :param nan_fill_enabled: Whether to write NaN for a float field that is
        missing or fails to convert, instead of skipping every field that shares its
        endpoint and index channel.
    """

    TYPE = "http_read"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: server.Key | None = None,
        name: str = "",
        rate: CrudeRate = 1,
        data_saving_disabled: bool = False,
        auto_start: bool = False,
        endpoints: list[ReadEndpoint] | None = None,
        nan_fill_enabled: bool = False,
    ) -> None:
        if internal is not None:
            self._internal = internal
            self.config = ReadConfig.model_validate(internal.config)
            return
        self._internal = task.Task(name=name, type=self.TYPE)
        self.config = ReadConfig(
            device=device,
            rate=Rate(rate),
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
            endpoints=endpoints if endpoints is not None else [],
            nan_fill_enabled=nan_fill_enabled,
        )
        task.assign_keys(self.config.endpoints)

    @override
    def write_bindings(self, client: UnaryClient) -> None:
        if self.config.device is not None:
            bindings.write(client, self.config.device, reads=self.config.endpoints)


class WriteTask(
    task.StarterStopperMixin, task.JSONConfigMixin[WriteConfig], task.Protocol
):
    """A write task for sending commands to HTTP endpoints.

    :param device: The key of the HTTP server to write to.
    :param name: A human-readable name for the task.
    :param auto_start: Whether to start the task automatically.
    :param endpoints: The endpoints to send commands to.
    """

    TYPE = "http_write"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: server.Key | None = None,
        name: str = "",
        auto_start: bool = False,
        endpoints: list[WriteEndpoint] | None = None,
    ) -> None:
        if internal is not None:
            self._internal = internal
            self.config = WriteConfig.model_validate(internal.config)
            return
        self._internal = task.Task(name=name, type=self.TYPE)
        self.config = WriteConfig(
            device=device,
            auto_start=auto_start,
            endpoints=endpoints if endpoints is not None else [],
        )
        task.assign_keys(self.config.endpoints)

    @override
    def write_bindings(self, client: UnaryClient) -> None:
        if self.config.device is not None:
            bindings.write(client, self.config.device, writes=self.config.endpoints)
