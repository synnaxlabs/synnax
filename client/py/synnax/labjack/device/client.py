#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Mapping
from typing import Any, Literal, overload

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax import channel, group as group_, project as project_
from synnax.group import member as group_member
from synnax.labjack.device import actions_gen
from synnax.labjack.device.actions_gen import Action
from synnax.labjack.device.types_gen import (
    Cursor,
    Device,
    Key,
    Model,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
    WhereInput,
)
from synnax.rack import Key as RackKey
from synnax.task.source import Refit, to_refit_request
from synnax.util import (
    DeleteRequest,
    DispatchRequest,
    request_where,
    returns_one,
    sole,
)
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    devices: list[Device]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    devices: list[Device]


class Client:
    """Creates, retrieves, updates, and deletes LabJack devices."""

    _client: UnaryClient
    _channels: channel.Retriever

    def __init__(self, *, client: UnaryClient, channels: channel.Retriever) -> None:
        self._client = client
        self._channels = channels

    @overload
    def create(self, devices: Device, *, rename_if_taken: bool = ...) -> Device: ...

    @overload
    def create(
        self, devices: list[Device], *, rename_if_taken: bool = ...
    ) -> list[Device]: ...

    def create(
        self, devices: Device | list[Device], *, rename_if_taken: bool = False
    ) -> Device | list[Device]:
        """Creates devices. The Core gives each one a pending status.

        :param devices: The devices to create.
        :param rename_if_taken: Whether a device whose name is taken gets the first free
            number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The stored devices, without their statuses.
        :raises ValidationError: If a device is invalid, its key exists, or its rack
            does not exist.
        """
        is_single = not isinstance(devices, list)
        req = _CreateRequest(
            devices=normalize(devices), rename_if_taken=rename_if_taken
        )
        res = self._client.send("/labjack/device/create", req, _CreateResponse)
        return res.devices[0] if is_single else res.devices

    def dispatch(self, key: Key, actions: Action | list[Action]) -> None:
        """Applies actions to a device, in order, in one transaction.

        :param key: The key of the device.
        :param actions: The actions to apply, such as ``labjack.device.set``. Paths
            take the snake_case form that the Core stores.
        :raises NotFoundError: If no device has the key.
        :raises ValidationError: If an action fails, or the result is invalid or
            changes the model.
        """
        req = DispatchRequest[Key, Action](key=key, actions=normalize(actions))
        self._client.send("/labjack/device/dispatch", req, Empty)

    def rename(self, key: Key, name: str) -> None:
        """Renames a device.

        :param key: The key of the device.
        :param name: The new name of the device.
        :raises NotFoundError: If no device has the key.
        :raises ValidationError: If the name is empty or has whitespace at an end.
        """
        action = actions_gen.set(actions_gen.SetPayload(path=["name"], value=name))
        self.dispatch(key, action)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes devices with their statuses. Deleting a missing device succeeds.

        :param keys: The keys of the devices to delete.
        """
        self._client.send(
            "/labjack/device/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def replace(
        self,
        key: Key,
        replacement: Key,
        *,
        ports: Mapping[channel.Key | str, int | str | None] | None = None,
        project: project_.Lookup | None = None,
        dry_run: bool = False,
    ) -> Refit:
        """Gives a device the hardware of another device, then deletes the other one.

        Use it when a new unit takes the place of a broken one. The device keeps its
        name, tasks, and channels. Start its tasks again to use the new hardware.

        The new device can be another model. A channel that the model has a port for
        stays at its port. Give each other channel a port in ports, or None to switch it
        off. A dry run lists these channels in unfit.

        :param key: The key of the device to keep.
        :param replacement: The key of the device whose hardware moves to the first.
        :param ports: The port of each channel that does not fit another model, such as
            "AIN9", by the key or the path of the channel. None switches it off.
        :param project: The project to read each path in: its key, its name, or the
            project.
        :param dry_run: Whether to return what would change, and change nothing.
        :returns: What changed in the tasks of the device. It is empty when the devices
            have the same model.
        :raises NotFoundError: If either device or a channel does not exist.
        :raises ValidationError: If the devices differ in rack, a task uses the
            replacement, or a channel that does not fit is not in ports.
        """
        return self._client.send(
            "/labjack/device/replace",
            to_refit_request(
                self._channels.in_project(project),
                key,
                replacement,
                ports or {},
                dry_run=dry_run,
            ),
            Refit,
        )

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves LabJack devices into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the LabJack devices into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/labjack/device/dispatch", keys, group)

    @overload
    def retrieve(self, key: Key, /, *, include_status: bool = ...) -> Device: ...

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        serial: filter.OrderedInput[int] = ...,
        model: filter.SetInput[Model] = ...,
        rack: filter.SetInput[RackKey] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Device: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: str,
        serial: filter.OrderedInput[int] = ...,
        model: filter.SetInput[Model] = ...,
        rack: filter.SetInput[RackKey] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Device: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        name: filter.StringInput = ...,
        serial: filter.OrderedInput[int] = ...,
        model: filter.SetInput[Model] = ...,
        rack: filter.SetInput[RackKey] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Device: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        serial: filter.OrderedInput[int] = ...,
        model: filter.SetInput[Model] = ...,
        rack: filter.SetInput[RackKey] = ...,
        keys: list[Key] | None = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
    ) -> Device: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        name: list[str] | filter.StringDict | filter.String = ...,
        serial: filter.OrderedInput[int] = ...,
        model: filter.SetInput[Model] = ...,
        rack: filter.SetInput[RackKey] = ...,
        keys: list[Key] | None = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        order: Order | None = ...,
        limit: int | None = ...,
        after: Cursor | None = ...,
        include_status: bool = ...,
        one: Literal[False] = ...,
    ) -> list[Device]: ...

    def retrieve(
        self,
        *args: filter.SetInput[Key],
        where: Where | None = None,
        keys: list[Key] | None = None,
        search_term: str = "",
        order: Order | None = None,
        limit: int | None = None,
        after: Cursor | None = None,
        include_status: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Device | list[Device]:
        """Retrieves devices. With no arguments, retrieves every device.

        Each filter field takes a value, a list of values, or an operator, and a device
        must match every field. A plain ``key``, by position or by keyword, or a plain
        ``handle`` or ``name`` returns one device.

        :param key: Keeps devices with this key.
        :param handle: Keeps devices with this handle.
        :param name: Keeps devices with this name.
        :param serial: Keeps devices with this serial number.
        :param model: Keeps devices of this model.
        :param rack: Keeps devices on this rack.
        :param and_: Keeps devices that match every filter in the list.
        :param or_: Keeps devices that match any filter in the list.
        :param not_: Keeps devices that do not match the filter.
        :param where: A filter tree that the devices must also match.
        :param keys: Keeps devices with one of these keys.
        :param search_term: Keeps the devices whose names match, closest match first.
        :param order: Sorts the devices. With no order, they come in no set order.
        :param limit: The most devices to return.
        :param after: Retrieves the devices strictly past this position in their order.
        :param include_status: Whether to fill the status of each device.
        :param one: Returns one device for any filter.
        :returns: One device for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of devices.
        :raises NotFoundError: If one device is wanted and none matches.
        :raises MultipleFoundError: If one device is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one device is wanted
            beside a limit or a cursor.
        """
        if args:
            (fields["key"],) = args
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            order=order,
            limit=limit,
            after=after,
            include_status=include_status,
        )
        res = self._client.send("/labjack/device/retrieve", req, RetrieveResponse)
        return sole("LabJack device", req, res.devices) if single else res.devices
