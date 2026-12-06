#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from synnax import task
from synnax.mqtt import broker
from synnax.mqtt.types_gen import (
    EdgeConfig,
    EdgeTag,
    ReadConfig,
    ReadEntry,
    WriteConfig,
    WriteTarget,
)
from x import control

INTEGRATION = "mqtt"


class ReadTask(
    task.StarterStopperMixin, task.JSONConfigMixin[ReadConfig], task.Protocol
):
    """A read task that subscribes to topics on an MQTT broker and writes the values
    in their payloads to Synnax channels.

    :param device: The key of the broker to read from.
    :param name: A human-readable name for the task.
    :param data_saving_disabled: Whether to only stream data for real-time consumption
        instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically.
    :param entries: The topics to read.
    """

    TYPE = "mqtt_read"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: broker.Key | None = None,
        name: str = "",
        data_saving_disabled: bool = False,
        auto_start: bool = False,
        entries: list[ReadEntry] | None = None,
    ) -> None:
        if internal is not None:
            self._internal = internal
            self.config = ReadConfig.model_validate(internal.config)
            return
        self._internal = task.Task(name=name, type=self.TYPE)
        self.config = ReadConfig(
            device=device,
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
            entries=entries if entries is not None else [],
        )


class WriteTask(
    task.StarterStopperMixin, task.JSONConfigMixin[WriteConfig], task.Protocol
):
    """A write task that publishes a message to an MQTT broker each time a value is
    written to the command channel of a target.

    :param device: The key of the broker to write to.
    :param name: A human-readable name for the task.
    :param auto_start: Whether to start the task automatically.
    :param targets: The topics to publish to.
    """

    TYPE = "mqtt_write"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: broker.Key | None = None,
        name: str = "",
        auto_start: bool = False,
        targets: list[WriteTarget] | None = None,
    ) -> None:
        if internal is not None:
            self._internal = internal
            self.config = WriteConfig.model_validate(internal.config)
            return
        self._internal = task.Task(name=name, type=self.TYPE)
        self.config = WriteConfig(
            device=device,
            auto_start=auto_start,
            targets=targets if targets is not None else [],
        )


class EdgeTask(
    task.StarterStopperMixin, task.JSONConfigMixin[EdgeConfig], task.Protocol
):
    """A task that is one Sparkplug B edge node. It publishes Synnax channels as the
    tags of the edge node, and writes inbound tag commands to Synnax channels.

    :param device: The key of the broker to publish to.
    :param name: A human-readable name for the task.
    :param group: The Sparkplug group ID of the edge node.
    :param edge_node: The Sparkplug edge node ID.
    :param authority: The control authority, from 0 to 255, of the writes that
        inbound tag commands make.
    :param auto_start: Whether to start the task automatically.
    :param tags: The tags the edge node publishes.
    """

    TYPE = "mqtt_sparkplug_edge"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: broker.Key | None = None,
        name: str = "",
        group: str = "",
        edge_node: str = "",
        authority: control.CrudeAuthority = 0,
        auto_start: bool = False,
        tags: list[EdgeTag] | None = None,
    ) -> None:
        if internal is not None:
            self._internal = internal
            self.config = EdgeConfig.model_validate(internal.config)
            return
        self._internal = task.Task(name=name, type=self.TYPE)
        self.config = EdgeConfig(
            device=device,
            group=group,
            edge_node=edge_node,
            authority=control.Authority(authority),
            auto_start=auto_start,
            tags=tags if tags is not None else [],
        )
