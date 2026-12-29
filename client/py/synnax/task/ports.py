#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from uuid import UUID

from pydantic import BaseModel, Field

from synnax import channel
from synnax.resource import ID
from synnax.task.types_gen import Key


class PortChange(BaseModel):
    """A channel to put on another port.

    Attributes:
        channel: The key, the path, or the payload of the channel.
        port: The port to put it on, such as "AIN9" on a LabJack, "ai9" or
            "port0/line3" on an NI device, or a node ID on an OPC UA server. For a port
            with a number, the number alone is enough.
        device: The key or the name of the device that has the port. Defaults to the
            device that the channel is on now.
        from_port: The port that the channel leaves. Only a channel that tasks use at
            several ports needs it.
        from_device: The key or the name of the device that the channel leaves. Only a
            channel that tasks use on several devices needs it.
        task: The key of the task that takes the channel, when several tasks use the
            device.
    """

    channel: channel.Key | str | channel.Payload
    port: int | str
    device: UUID | str | None = None
    from_port: str | None = None
    from_device: UUID | str | None = None
    task: Key | None = None


class Port(BaseModel):
    """A port, and the task that uses it.

    Attributes:
        device: The resource ID of the device.
        address: The port on the device.
        device_name: The name of the device.
        task: The key of the task.
        task_name: The name of the task.
    """

    device: ID
    address: str
    device_name: str
    task: Key
    task_name: str


class PortMove(BaseModel):
    """The channels of one task entry that went to another port. A channel that gave its
    port up in a swap has its own move.

    Attributes:
        channels: The keys of the channels: an output moves with its state.
        from_: The port that they left.
        to: The port that they are on.
    """

    channels: list[channel.Key]
    from_: Port = Field(alias="from")
    to: Port


class PortNeed(BaseModel):
    """A channel that also uses a port that did not move with it, such as the cold
    junction of a thermocouple or the terminal of a counter.

    Attributes:
        channel: The key of the channel.
        address: The other port, which its entry still names.
    """

    channel: channel.Key
    address: str


class PortChanges(BaseModel):
    """What a change of ports did.

    Attributes:
        moved: The entries that went to another port.
        created: The keys of the tasks that the Core made for a device that had none.
        emptied: The keys of the tasks that have no channels left.
        needs: The channels to check, because they also use a port that did not move
            with them.
        stop: The keys of the running tasks to stop first: the ones that have no
            channels left, and the ones that hold what another task takes.
        deploy: The keys of the tasks to start after that, in order, so that the change
            takes effect: the ones that ran, and the ones that took a channel from one
            that ran.
    """

    moved: list[PortMove] = []
    created: list[Key] = []
    emptied: list[Key] = []
    needs: list[PortNeed] = []
    stop: list[Key] = []
    deploy: list[Key] = []


class _Change(BaseModel):
    channel: channel.Key
    to: str
    device: str = ""
    from_: str = Field(default="", serialization_alias="from")
    from_device: str = ""
    task: Key | None = None


class ChangePortRequest(BaseModel):
    """Asks the Core to put channels on other ports."""

    changes: list[_Change]
    swap: bool
    dry_run: bool


def to_request(
    retriever: channel.Retriever,
    changes: list[PortChange],
    *,
    swap: bool,
    dry_run: bool,
) -> ChangePortRequest:
    """Returns the request for changes, with the key of each channel.

    :raises NotFoundError: If no channel has the key or the path of a change.
    """
    keys = [ch.key for ch in retriever.look_up([c.channel for c in changes])]
    return ChangePortRequest(
        changes=[
            _Change(
                channel=key,
                to=str(c.port),
                device=str(c.device or ""),
                from_=c.from_port or "",
                from_device=str(c.from_device or ""),
                task=c.task,
            )
            for key, c in zip(keys, changes, strict=True)
        ],
        swap=swap,
        dry_run=dry_run,
    )
