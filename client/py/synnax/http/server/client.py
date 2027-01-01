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
from synnax.http.server import actions_gen
from synnax.http.server.types_gen import (
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Server,
    Where,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x.lists import normalize

SET_CHANNEL = "sy_http_server_set"
DELETE_CHANNEL = "sy_http_server_delete"


class _CreateRequest(BaseModel):
    servers: list[Server]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    servers: list[Server] = Field(default_factory=list)


class Client:
    """Creates, retrieves, edits, and deletes HTTP servers in a Core."""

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
        """Creates HTTP servers. Use ``dispatch`` to edit a server that exists.

        :param servers: The server to create, or a list of servers.
        :param rename_if_taken: Whether a server whose name is taken gets the first free
            number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created server, or the list of created servers.
        :raises ValidationError: If a server is invalid, its key exists, or it names a
            rack or secret that does not exist.
        """
        res = self._client.send(
            "/http/server/create",
            _CreateRequest(servers=normalize(servers), rename_if_taken=rename_if_taken),
            _CreateResponse,
        )
        return res.servers[0] if isinstance(servers, Server) else res.servers

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Server: ...

    @overload
    def retrieve(
        self,
        *,
        name: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Server: ...

    @overload
    def retrieve(
        self,
        *,
        handle: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Server: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
        **fields: Any,
    ) -> Server: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        order: Order | None = ...,
        limit: int | None = ...,
        after: Cursor | None = ...,
        include_status: bool = ...,
        one: Literal[False] = ...,
        **fields: Any,
    ) -> list[Server]: ...

    def retrieve(
        self,
        key: Key | None = None,
        *,
        where: Where | None = None,
        search_term: str = "",
        order: Order | None = None,
        limit: int | None = None,
        after: Cursor | None = None,
        include_status: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Server | list[Server]:
        """Retrieves HTTP servers. With no arguments, retrieves every server.

        Each filter field (``key``, ``handle``, ``name``, and ``rack``) takes a value, a
        list of values, or an operator, and a server must match every field.

        :param key: Retrieves the one server with this key.
        :param where: A filter tree that the servers must also match.
        :param search_term: A fuzzy search term matched against server names.
        :param order: Sorts the servers. With no order, they come in no set order.
        :param limit: The maximum number of servers to retrieve.
        :param after: Retrieves the servers strictly past this position in their order.
        :param include_status: Whether to populate the status of each server.
        :param one: Returns one server for any filter.
        :returns: One server for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of servers.
        :raises NotFoundError: If one server is wanted and none matches.
        :raises MultipleFoundError: If one server is wanted and more than one matches.
        """
        if key is not None:
            fields["key"] = key
        single = returns_one(fields, one, limit=limit, after=after)
        req = RetrieveRequest(
            where=request_where(Where, where, fields),
            search_term=search_term,
            order=order,
            limit=limit,
            after=after,
            include_status=include_status,
        )
        res = self._client.send("/http/server/retrieve", req, RetrieveResponse)
        return sole("HTTP server", req, res.servers) if single else res.servers

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to an HTTP server in one transaction. Paths take the
        snake_case field names of the server.

        :param key: The key of the server to edit.
        :param actions: The action to apply, or a list of actions applied in order.
        :raises NotFoundError: If no server has the given key.
        :raises ValidationError: If an action fails or the result is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/http/server/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes HTTP servers with their statuses.

        :param keys: The key of the server to delete, or a list of keys.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/http/server/delete", req, Empty)

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves HTTP servers into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the HTTP servers into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/http/server/dispatch", keys, group)
