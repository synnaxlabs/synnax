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
from synnax.udp.socket.actions_gen import Action
from synnax.udp.socket.types_gen import (
    Cursor,
    Key,
    RetrieveRequest,
    RetrieveResponse,
    Socket,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    sockets: list[Socket]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    sockets: list[Socket]


class Client:
    """Creates, retrieves, dispatches actions to, and deletes UDP sockets."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(self, sockets: Socket, *, rename_if_taken: bool = ...) -> Socket: ...

    @overload
    def create(
        self, sockets: list[Socket], *, rename_if_taken: bool = ...
    ) -> list[Socket]: ...

    def create(
        self, sockets: Socket | list[Socket], *, rename_if_taken: bool = False
    ) -> Socket | list[Socket]:
        """Creates sockets. The Core gives each new socket a disabled status, since
        nothing monitors a UDP socket.

        :param sockets: The sockets to create.
        :param rename_if_taken: Whether a socket whose name is taken gets the first free
            number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The stored sockets, without their statuses.
        :raises ValidationError: If a socket is invalid, its rack does not exist, or
            another socket holds its key.
        """
        is_single = not isinstance(sockets, list)
        req = _CreateRequest(
            sockets=normalize(sockets), rename_if_taken=rename_if_taken
        )
        res = self._client.send("/udp/socket/create", req, _CreateResponse)
        return res.sockets[0] if is_single else res.sockets

    def dispatch(self, key: Key, actions: Action | list[Action]) -> None:
        """Applies actions to a socket, in order, in one transaction.

        :param key: The key of the socket.
        :param actions: The actions to apply, such as ``udp.socket.set``. Paths
            take the snake_case form that the Core stores.
        :raises NotFoundError: If no socket has the key.
        :raises ValidationError: If an action fails or the result is invalid.
        """
        req = DispatchRequest[Key, Action](key=key, actions=normalize(actions))
        self._client.send("/udp/socket/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes sockets with their statuses. Deleting a missing socket succeeds.

        :param keys: The keys of the sockets to delete.
        """
        self._client.send(
            "/udp/socket/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves UDP sockets into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the UDP sockets into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/udp/socket/dispatch", keys, group)

    @overload
    def retrieve(self, key: Key, /, *, include_status: bool = ...) -> Socket: ...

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
    ) -> Socket: ...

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
    ) -> Socket: ...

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
    ) -> Socket: ...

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
    ) -> Socket: ...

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
    ) -> list[Socket]: ...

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
    ) -> Socket | list[Socket]:
        """Retrieves sockets. With no arguments, retrieves every socket.

        Each filter field takes a value, a list of values, or an operator, and a socket
        must match every field. A plain ``key``, by position or by keyword, or a plain
        ``handle`` or ``name`` returns one socket.

        :param key: Keeps sockets with this key.
        :param handle: Keeps sockets with this handle.
        :param name: Keeps sockets with this name.
        :param rack: Keeps sockets on this rack.
        :param and_: Keeps sockets that match every filter in the list.
        :param or_: Keeps sockets that match any filter in the list.
        :param not_: Keeps sockets that do not match the filter.
        :param where: A filter tree that the sockets must also match.
        :param keys: Keeps sockets with one of these keys.
        :param search_term: Keeps the sockets whose names match, closest match first.
        :param limit: The most sockets to return.
        :param after: Retrieves the sockets past this position in the order: the key of
            the last one on the page before, and its name when the order sorts by
            name.
        :param include_status: Whether to fill the status of each socket.
        :param one: Returns one socket for any filter.
        :returns: One socket for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of sockets.
        :raises NotFoundError: If one socket is wanted and none matches.
        :raises MultipleFoundError: If one socket is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one socket is wanted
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
        res = self._client.send("/udp/socket/retrieve", req, RetrieveResponse)
        return sole("UDP socket", req, res.sockets) if single else res.sockets
