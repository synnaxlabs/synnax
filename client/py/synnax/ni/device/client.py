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

from pydantic import BaseModel, Field

from freighter import Empty, UnaryClient
from synnax import channel, group as group_, project as project_
from synnax.group import member as group_member
from synnax.ni.device import actions_gen
from synnax.ni.device.actions_gen import Action
from synnax.ni.device.types_gen import (
    Cursor,
    Device,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
)
from synnax.task.source import Refit, to_refit_request
from synnax.util import (
    DeleteRequest,
    DispatchRequest,
    request_where,
    returns_one,
    sole,
)
from x.lists import normalize

SET_CHANNEL = "sy_ni_device_set"
DELETE_CHANNEL = "sy_ni_device_delete"


class _CreateRequest(BaseModel):
    devices: list[Device]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    devices: list[Device] = Field(default_factory=list)


class Client:
    """Creates, retrieves, updates, and deletes NI devices in a Core."""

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
        """Creates NI devices.

        :param devices: The device to create, or a list of devices.
        :param rename_if_taken: Whether a device whose name is taken gets the first free
            number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created device, or the list of created devices.
        """
        res = self._client.send(
            "/ni/device/create",
            _CreateRequest(devices=normalize(devices), rename_if_taken=rename_if_taken),
            _CreateResponse,
        )
        return res.devices[0] if isinstance(devices, Device) else res.devices

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Device: ...

    @overload
    def retrieve(
        self,
        *,
        name: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Device: ...

    @overload
    def retrieve(
        self,
        *,
        handle: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Device: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
        **fields: Any,
    ) -> Device: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        order: Order | None = ...,
        after: Cursor | None = ...,
        include_status: bool = ...,
        one: Literal[False] = ...,
        **fields: Any,
    ) -> list[Device]: ...

    def retrieve(
        self,
        key: Key | None = None,
        *,
        where: Where | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        include_status: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Device | list[Device]:
        """Retrieves NI devices. With no arguments, retrieves every device.

        Each filter field (``key``, ``handle``, ``name``, ``serial``, ``resource_name``,
        ``model``, ``alias``, ``rack``, and ``chassis``) takes a value, a list of
        values, or an operator, and a device must match every field. ``nested=True``
        selects the devices in a chassis, and ``nested=False`` the standalone devices.

        :param key: Retrieves the one device with this key.
        :param where: A filter tree that the devices must also match.
        :param search_term: A fuzzy search term matched against device names.
        :param limit: The maximum number of devices to retrieve.
        :param order: The order of the devices. Defaults to no set order.
        :param after: Retrieves the devices past this position in the order.
        :param include_status: Whether to populate the status of each device.
        :param one: Returns one device for any filter.
        :returns: One device for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of devices.
        :raises NotFoundError: If one device is wanted and none matches.
        :raises MultipleFoundError: If one device is wanted and more than one matches.
        """
        if key is not None:
            fields["key"] = key
        single = returns_one(fields, one, limit=limit, after=after)
        req = RetrieveRequest(
            where=request_where(Where, where, fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
            include_status=include_status,
        )
        res = self._client.send("/ni/device/retrieve", req, RetrieveResponse)
        return sole("NI device", req, res.devices) if single else res.devices

    def dispatch(self, key: Key, actions: Action | list[Action]) -> None:
        """Applies actions to an NI device, in order, in one transaction. Each action
        edits only its path, so fields that no action names keep their stored values.

        :param key: The key of the device.
        :param actions: The actions to apply, such as ``ni.device.set``. Paths take the
            snake_case form that the Core stores.
        :raises NotFoundError: If no device has the key.
        :raises ValidationError: If an action fails, or the result is invalid.
        """
        req = DispatchRequest[Key, Action](key=key, actions=normalize(actions))
        self._client.send("/ni/device/dispatch", req, Empty)

    def rename(self, key: Key, name: str) -> None:
        """Renames an NI device.

        :param key: The key of the device.
        :param name: The new name of the device.
        :raises NotFoundError: If no device has the key.
        :raises ValidationError: If the name is empty or has whitespace at an end.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes NI devices.

        :param keys: The key of the device to delete, or a list of keys.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/ni/device/delete", req, Empty)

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
            "ai9", by the key or the path of the channel. None switches it off.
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
            "/ni/device/replace",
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
        """Moves NI devices into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the NI devices into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/ni/device/dispatch", keys, group)
