#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from collections.abc import Mapping
from uuid import UUID

from pydantic import BaseModel, Field

from synnax import channel
from synnax.resource import ID
from synnax.task.types_gen import Key


class SourceChange(BaseModel):
    """A channel to give another source, or an output to send somewhere else.

    Attributes:
        channel: The key, the path, or the payload of the channel.
        address: The place on the device to go to: a port such as "AIN9" on a LabJack
            or "ai9" on an NI device, an entry of an EtherCAT device, a register, a tag,
            or a node ID. For a port with a number, the number alone is enough.
        device: The key or the name of the device to go to. Defaults to the device that
            the channel is on now.
        from_address: The address that the channel leaves. Only a channel that tasks use
            at several addresses needs it.
        from_device: The key or the name of the device that the channel leaves. Only a
            channel that tasks use on several devices needs it.
        task: The key of the task that takes the channel, when several tasks use the
            device.
    """

    channel: channel.Key | str | channel.Payload
    address: int | str
    device: UUID | str | None = None
    from_address: str | None = None
    from_device: UUID | str | None = None
    task: Key | None = None


class Place(BaseModel):
    """A place on a device, and the task that uses it.

    Attributes:
        device: The resource ID of the device.
        address: The port, entry, register, tag, or node on the device.
        device_name: The name of the device.
        task: The key of the task.
        task_name: The name of the task.
    """

    device: ID
    address: str
    device_name: str
    task: Key
    task_name: str


class SourceMove(BaseModel):
    """The channels of one task entry that went to another place. A channel that gave
    its place up in a swap has its own move.

    Attributes:
        channels: The keys of the channels: an output moves with its state.
        from_: The place that they left.
        to: The place that they are at.
    """

    channels: list[channel.Key]
    from_: Place = Field(alias="from")
    to: Place


class SourceNeed(BaseModel):
    """A channel that also uses a port that did not move with it, such as the cold
    junction of a thermocouple or the terminal of a counter.

    Attributes:
        channel: The key of the channel.
        address: The other port, which its entry still names.
    """

    channel: channel.Key
    address: str


class SourceNote(BaseModel):
    """What some channels lose at their new source, such as a part of their range.

    Attributes:
        channels: The keys of the channels.
        note: What they lose.
    """

    channels: list[channel.Key]
    note: str


class SourceChanges(BaseModel):
    """What a change of source did.

    Attributes:
        moved: The entries that went to another place.
        created: The keys of the tasks that the Core made for a device that had none.
        emptied: The keys of the tasks that have no channels left.
        all_off: The keys of the tasks whose channels are now all switched off.
        adjusted: What channels lose at their new source, one for each kind of loss.
        cleared_tares: The keys of the channels whose tare ends: they read another way
            now, or are switched off.
        needs: The channels to check, because they also use a port that did not move
            with them.
        stop: The keys of the running tasks to stop before a task of deploy starts: the
            ones that have no channels left or on, and the ones that hold what another
            task takes.
        deploy: The keys of the tasks to deploy, then to start in order, so that the
            change takes effect: the ones that ran, and the ones that took a channel
            from one that ran.
    """

    moved: list[SourceMove] = []
    created: list[Key] = []
    emptied: list[Key] = []
    all_off: list[Key] = []
    adjusted: list[SourceNote] = []
    cleared_tares: list[channel.Key] = []
    needs: list[SourceNeed] = []
    stop: list[Key] = []
    deploy: list[Key] = []


class Unfit(BaseModel):
    """The channels of one task entry that cannot stay at their port on a new device.

    Attributes:
        channels: The keys of the channels: an output comes with its state.
        address: The port that they had.
        task: The key of the task of the entry.
        reason: Why they cannot stay there.
        no_address: Whether no other port of the new device can take them.
    """

    channels: list[channel.Key]
    address: str
    task: Key
    reason: str
    no_address: bool = False


class Refit(SourceChanges):
    """How the tasks of a device changed to fit the ports of another model.

    Attributes:
        unfit: The channels that could not stay at their port, with the ones that got
            another port.
    """

    unfit: list[Unfit] = []


class _Change(BaseModel):
    channel: channel.Key
    to: str
    device: str = ""
    from_: str = Field(default="", serialization_alias="from")
    from_device: str = ""
    task: Key | None = None


class ChangeSourceRequest(BaseModel):
    """Asks the Core to change the sources and outputs of channels."""

    changes: list[_Change]
    swap: bool
    dry_run: bool


def to_request(
    retriever: channel.Retriever,
    changes: list[SourceChange],
    *,
    swap: bool,
    dry_run: bool,
) -> ChangeSourceRequest:
    """Returns the request for changes, with the key of each channel.

    :raises NotFoundError: If no channel has the key or the path of a change.
    """
    keys = [ch.key for ch in retriever.look_up([c.channel for c in changes])]
    return ChangeSourceRequest(
        changes=[
            _Change(
                channel=key,
                to=str(c.address),
                device=str(c.device or ""),
                from_=c.from_address or "",
                from_device=str(c.from_device or ""),
                task=c.task,
            )
            for key, c in zip(keys, changes, strict=True)
        ],
        swap=swap,
        dry_run=dry_run,
    )


class RefitRequest(BaseModel):
    """Asks the Core to replace a device, and says which channels change."""

    key: UUID
    replacement: UUID
    changes: list[_Change]
    disable: list[channel.Key]
    dry_run: bool


def to_refit_request(
    retriever: channel.Retriever,
    key: UUID,
    replacement: UUID,
    ports: Mapping[channel.Key | str, int | str | None],
    *,
    dry_run: bool,
) -> RefitRequest:
    """Returns the request that gives each channel of ports its port, and switches off
    each one that has None.

    :raises NotFoundError: If no channel has a key or a path of ports.
    """
    keys = [ch.key for ch in retriever.look_up(list(ports))] if ports else []
    pairs = list(zip(keys, ports.values(), strict=True))
    return RefitRequest(
        key=key,
        replacement=replacement,
        changes=[_Change(channel=k, to=str(p)) for k, p in pairs if p is not None],
        disable=[k for k, p in pairs if p is None],
        dry_run=dry_run,
    )
