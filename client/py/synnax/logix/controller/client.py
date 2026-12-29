#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, Literal, overload

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax import group as group_
from synnax.group import member as group_member
from synnax.logix.controller.actions_gen import Action
from synnax.logix.controller.types_gen import (
    Controller,
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
    WhereInput,
)
from synnax.rack import Key as RackKey
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    controllers: list[Controller]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    controllers: list[Controller]


class Client:
    """Creates, retrieves, dispatches actions to, and deletes Logix controllers."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self, controllers: Controller, *, rename_if_taken: bool = ...
    ) -> Controller: ...

    @overload
    def create(
        self, controllers: list[Controller], *, rename_if_taken: bool = ...
    ) -> list[Controller]: ...

    def create(
        self,
        controllers: Controller | list[Controller],
        *,
        rename_if_taken: bool = False,
    ) -> Controller | list[Controller]:
        """Creates controllers. The Core gives each new controller a pending status.

        :param controllers: The controllers to create.
        :param rename_if_taken: Whether a controller whose name is taken gets the first
            free number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The stored controllers, without their statuses.
        :raises ValidationError: If a controller is invalid, its rack does not exist or
            does not run Logix, or another controller holds its key.
        """
        is_single = not isinstance(controllers, list)
        req = _CreateRequest(
            controllers=normalize(controllers), rename_if_taken=rename_if_taken
        )
        res = self._client.send("/logix/controller/create", req, _CreateResponse)
        return res.controllers[0] if is_single else res.controllers

    def dispatch(self, key: Key, actions: Action | list[Action]) -> None:
        """Applies actions to a controller, in order, in one transaction.

        :param key: The key of the controller.
        :param actions: The actions to apply, such as ``logix.controller.set``. Paths
            take the snake_case form that the Core stores.
        :raises NotFoundError: If no controller has the key.
        :raises ValidationError: If an action fails or the result is invalid.
        """
        req = DispatchRequest[Key, Action](key=key, actions=normalize(actions))
        self._client.send("/logix/controller/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes controllers with their statuses. Deleting a missing controller
        succeeds.

        :param keys: The keys of the controllers to delete.
        """
        self._client.send(
            "/logix/controller/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves Logix controllers into a group, or out of their group when group is
        None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the Logix controllers into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/logix/controller/dispatch", keys, group)

    @overload
    def retrieve(self, key: Key, /, *, include_status: bool = ...) -> Controller: ...

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        rack: filter.SetInput[RackKey] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Controller: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: str,
        rack: filter.SetInput[RackKey] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Controller: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        name: filter.StringInput = ...,
        rack: filter.SetInput[RackKey] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Controller: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        rack: filter.SetInput[RackKey] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
    ) -> Controller: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        name: list[str] | filter.StringDict | filter.String = ...,
        rack: filter.SetInput[RackKey] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        order: Order | None = ...,
        limit: int | None = ...,
        after: Cursor | None = ...,
        include_status: bool = ...,
        one: Literal[False] = ...,
    ) -> list[Controller]: ...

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
    ) -> Controller | list[Controller]:
        """Retrieves controllers. With no arguments, retrieves every controller.

        Each filter field takes a value, a list of values, or an operator, and a
        controller must match every field. A plain ``key``, by position or by keyword,
        or a plain ``handle`` or ``name`` returns one controller.

        :param key: Keeps controllers with this key.
        :param handle: Keeps controllers with this handle.
        :param name: Keeps controllers with this name.
        :param rack: Keeps controllers on this rack.
        :param where: A filter tree that the controllers must also match.
        :param keys: Keeps controllers with one of these keys.
        :param search_term: Keeps the controllers whose names match, closest match
            first.
        :param order: Sorts the controllers. With no order, they come in no set order.
        :param limit: The most controllers to return.
        :param after: Retrieves the controllers past this position in the order: the key
            of the last one on the page before, and its name when the order sorts by
            name.
        :param include_status: Whether to fill the status of each controller.
        :param one: Returns one controller for any filter.
        :returns: One controller for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of controllers.
        :raises NotFoundError: If one controller is wanted and none matches.
        :raises MultipleFoundError: If one controller is wanted and more than one
            matches.
        :raises ValidationError: If a filter field is None, or if one controller is
            wanted beside a limit or a cursor.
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
        res = self._client.send("/logix/controller/retrieve", req, RetrieveResponse)
        return (
            sole("Logix controller", req, res.controllers)
            if single
            else res.controllers
        )
