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
from synnax.rack import Key as RackKey
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from synnax.websocket.server.actions_gen import Action
from synnax.websocket.server.types_gen import (
    Cursor,
    Key,
    RetrieveRequest,
    RetrieveResponse,
    Server,
    Where,
    WhereInput,
)
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    servers: list[Server]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    servers: list[Server]


class Client:
    """Creates, retrieves, dispatches actions to, and deletes WebSocket servers."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(self, servers: Server, *, rename_if_taken: bool = ...) -> Server: ...

    @overload
    def create(
        self, servers: list[Server], *, rename_if_taken: bool = ...
    ) -> list[Server]: ...

    def create(
        self, servers: Server | list[Server], *, rename_if_taken: bool = False
    ) -> Server | list[Server]:
        """Creates servers. The Core gives each new server a pending status.

        :param servers: The servers to create.
        :param rename_if_taken: Whether a server whose name is taken gets the first free
            number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The stored servers, without their statuses.
        :raises ValidationError: If a server is invalid, another server holds its key,
            or it names a rack, secret, or certificate that does not exist.
        """
        is_single = not isinstance(servers, list)
        req = _CreateRequest(
            servers=normalize(servers), rename_if_taken=rename_if_taken
        )
        res = self._client.send("/websocket/server/create", req, _CreateResponse)
        return res.servers[0] if is_single else res.servers

    def dispatch(self, key: Key, actions: Action | list[Action]) -> None:
        """Applies actions to a server, in order, in one transaction.

        :param key: The key of the server.
        :param actions: The actions to apply, such as ``websocket.server.set``. Paths
            take the snake_case form that the Core stores.
        :raises NotFoundError: If no server has the key.
        :raises ValidationError: If an action fails or the result is invalid.
        """
        req = DispatchRequest[Key, Action](key=key, actions=normalize(actions))
        self._client.send("/websocket/server/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes servers with their statuses. Deleting a missing server succeeds.

        :param keys: The keys of the servers to delete.
        """
        self._client.send(
            "/websocket/server/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves WebSocket servers into a group, or out of their group when group is
        None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the WebSocket servers into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/websocket/server/dispatch", keys, group)

    @overload
    def retrieve(self, key: Key, /, *, include_status: bool = ...) -> Server: ...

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
    ) -> Server: ...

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
    ) -> Server: ...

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
    ) -> Server: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        rack: filter.SetInput[RackKey] = ...,
        keys: list[Key] | None = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
    ) -> Server: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        name: list[str] | filter.StringDict | filter.String = ...,
        rack: filter.SetInput[RackKey] = ...,
        keys: list[Key] | None = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        after: Cursor | None = ...,
        include_status: bool = ...,
        one: Literal[False] = ...,
    ) -> list[Server]: ...

    def retrieve(
        self,
        *args: filter.SetInput[Key],
        where: Where | None = None,
        keys: list[Key] | None = None,
        search_term: str = "",
        limit: int | None = None,
        after: Cursor | None = None,
        include_status: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Server | list[Server]:
        """Retrieves servers. With no arguments, retrieves every server.

        Each filter field takes a value, a list of values, or an operator, and a server
        must match every field. A plain ``key``, by position or by keyword, or a plain
        ``handle`` or ``name`` returns one server.

        :param key: Keeps servers with this key.
        :param handle: Keeps servers with this handle.
        :param name: Keeps servers with this name.
        :param rack: Keeps servers on this rack.
        :param and_: Keeps servers that match every filter in the list.
        :param or_: Keeps servers that match any filter in the list.
        :param not_: Keeps servers that do not match the filter.
        :param where: A filter tree that the servers must also match.
        :param keys: Keeps servers with one of these keys.
        :param search_term: Keeps the servers whose names match, closest match first.
        :param limit: The most servers to return.
        :param after: Retrieves the servers past this position in the order: the key of
            the last one on the page before, and its name when the order sorts by
            name.
        :param include_status: Whether to fill the status of each server.
        :param one: Returns one server for any filter.
        :returns: One server for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of servers.
        :raises NotFoundError: If one server is wanted and none matches.
        :raises MultipleFoundError: If one server is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one server is wanted
            beside a limit or a cursor.
        """
        if args:
            (fields["key"],) = args
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            limit=limit,
            after=after,
            include_status=include_status,
        )
        res = self._client.send("/websocket/server/retrieve", req, RetrieveResponse)
        return sole("WebSocket server", req, res.servers) if single else res.servers
