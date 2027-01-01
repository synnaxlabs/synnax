#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, Literal, overload

from pydantic import BaseModel, Field

from freighter import Empty, UnaryClient
from synnax import group as group_
from synnax.group import member as group_member
from synnax.ni.chassis import actions_gen
from synnax.ni.chassis.actions_gen import Action
from synnax.ni.chassis.types_gen import (
    Chassis,
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x.lists import normalize

SET_CHANNEL = "sy_ni_chassis_set"
DELETE_CHANNEL = "sy_ni_chassis_delete"


class _CreateRequest(BaseModel):
    chassis: list[Chassis]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    chassis: list[Chassis] = Field(default_factory=list)


class Client:
    """Creates, retrieves, updates, and deletes NI chassis in a Core."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(self, chassis: Chassis, *, rename_if_taken: bool = ...) -> Chassis: ...

    @overload
    def create(
        self, chassis: list[Chassis], *, rename_if_taken: bool = ...
    ) -> list[Chassis]: ...

    def create(
        self, chassis: Chassis | list[Chassis], *, rename_if_taken: bool = False
    ) -> Chassis | list[Chassis]:
        """Creates NI chassis.

        :param chassis: The chassis to create, or a list of chassis.
        :param rename_if_taken: Whether a chassis whose name is taken gets the first
            free number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created chassis, or the list of created chassis.
        """
        res = self._client.send(
            "/ni/chassis/create",
            _CreateRequest(chassis=normalize(chassis), rename_if_taken=rename_if_taken),
            _CreateResponse,
        )
        return res.chassis[0] if isinstance(chassis, Chassis) else res.chassis

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Chassis: ...

    @overload
    def retrieve(
        self,
        *,
        name: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Chassis: ...

    @overload
    def retrieve(
        self,
        *,
        handle: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Chassis: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
        **fields: Any,
    ) -> Chassis: ...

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
    ) -> list[Chassis]: ...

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
    ) -> Chassis | list[Chassis]:
        """Retrieves NI chassis. With no arguments, retrieves every chassis.

        Each filter field (``key``, ``handle``, ``name``, ``serial``, ``resource_name``,
        ``alias``, ``model``, and ``rack``) takes a value, a list of values, or an
        operator, and a chassis must match every field.

        :param key: Retrieves the one chassis with this key.
        :param where: A filter tree that the chassis must also match.
        :param search_term: A fuzzy search term matched against chassis names.
        :param limit: The maximum number of chassis to retrieve.
        :param order: The order of the chassis. Defaults to no set order.
        :param after: Retrieves the chassis past this position in the order.
        :param include_status: Whether to populate the status of each chassis.
        :param one: Returns one chassis for any filter.
        :returns: One chassis for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of chassis.
        :raises NotFoundError: If one chassis is wanted and none matches.
        :raises MultipleFoundError: If one chassis is wanted and more than one matches.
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
        res = self._client.send("/ni/chassis/retrieve", req, RetrieveResponse)
        return sole("NI chassis", req, res.chassis) if single else res.chassis

    def dispatch(self, key: Key, actions: Action | list[Action]) -> None:
        """Applies actions to an NI chassis, in order, in one transaction. Each action
        edits only its path, so fields that no action names keep their stored values.

        :param key: The key of the chassis.
        :param actions: The actions to apply, such as ``ni.chassis.set``. Paths take
            the snake_case form that the Core stores.
        :raises NotFoundError: If no chassis has the key.
        :raises ValidationError: If an action fails, or the result is invalid.
        """
        req = DispatchRequest[Key, Action](key=key, actions=normalize(actions))
        self._client.send("/ni/chassis/dispatch", req, Empty)

    def rename(self, key: Key, name: str) -> None:
        """Renames an NI chassis.

        :param key: The key of the chassis.
        :param name: The new name of the chassis.
        :raises NotFoundError: If no chassis has the key.
        :raises ValidationError: If the name is empty or has whitespace at an end.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes NI chassis.

        :param keys: The key of the chassis to delete, or a list of keys.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/ni/chassis/delete", req, Empty)

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves NI chassis into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the NI chassis into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/ni/chassis/dispatch", keys, group)
