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
from synnax import group as group_, task
from synnax.group import member as group_member
from synnax.opcua.server import actions_gen
from synnax.opcua.server.browse import (
    BROWSE_COMMAND_TYPE,
    BROWSE_VARIABLES_COMMAND_TYPE,
    SCAN_TYPE,
    BrowseResult,
    BrowseVariablesResult,
)
from synnax.opcua.server.types_gen import (
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Server,
    Where,
    WhereInput,
)
from synnax.rack import Key as RackKey
from synnax.status import VARIANT_ERROR, VARIANT_WARNING
from synnax.telem import CrudeTimeSpan
from synnax.util import DeleteRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    servers: list[Server]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    servers: list[Server]


class _DispatchRequest(BaseModel):
    key: Key
    actions: list[actions_gen.Action]


class Client:
    """Creates, retrieves, dispatches to, and deletes OPC UA servers."""

    _client: UnaryClient
    _tasks: task.Client | None

    def __init__(
        self, *, client: UnaryClient, tasks: task.Client | None = None
    ) -> None:
        self._client = client
        self._tasks = tasks

    @overload
    def create(self, servers: Server, *, rename_if_taken: bool = ...) -> Server: ...

    @overload
    def create(
        self, servers: list[Server], *, rename_if_taken: bool = ...
    ) -> list[Server]: ...

    def create(
        self, servers: Server | list[Server], *, rename_if_taken: bool = False
    ) -> Server | list[Server]:
        """Creates servers. The Core gives each one a pending status.

        :param servers: The servers to create.
        :param rename_if_taken: Whether a server whose name is taken gets the first free
            number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The stored servers, without their statuses.
        :raises ValidationError: If a server is invalid or its key exists, or if its
            rack, password, or certificates do not exist.
        """
        is_single = not isinstance(servers, list)
        req = _CreateRequest(
            servers=normalize(servers), rename_if_taken=rename_if_taken
        )
        res = self._client.send("/opcua/server/create", req, _CreateResponse)
        return res.servers[0] if is_single else res.servers

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a server, in order, in one transaction. An empty list
        does nothing and does not check the key.

        :param key: The key of the server.
        :param actions: The actions to apply, such as ``opcua.server.set``. A path
            segment into a list names the ``key`` of an entry.
        :raises NotFoundError: If no server has the key.
        :raises ValidationError: If an action is invalid or the result is not a valid
            server.
        """
        req = _DispatchRequest(key=key, actions=normalize(actions))
        self._client.send("/opcua/server/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes servers with their statuses. Deleting a missing server succeeds.

        :param keys: The keys of the servers to delete.
        """
        self._client.send(
            "/opcua/server/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves OPC UA servers into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the OPC UA servers into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/opcua/server/dispatch", keys, group)

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Server: ...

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
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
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
    ) -> list[Server]: ...

    def retrieve(
        self,
        key: filter.SetInput[Key] | None = None,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        search_term: str = "",
        order: Order | None = None,
        limit: int | None = None,
        after: Cursor | None = None,
        include_status: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Server | list[Server]:
        """Retrieves servers. With no arguments, retrieves every server.

        Each filter field takes a value, a list of values, or an operator, and a server
        must match every field. A plain ``key``, ``handle``, or ``name`` returns one
        server.

        :param key: Keeps servers with this key.
        :param handle: Keeps servers with this handle.
        :param name: Keeps servers with this name.
        :param rack: Keeps servers on this rack.
        :param where: A filter tree that the servers must also match.
        :param keys: Keeps servers with one of these keys.
        :param search_term: Keeps the servers whose names match, closest match first.
        :param order: Sorts the servers. With no order, they come in no set order.
        :param limit: The most servers to return.
        :param after: Retrieves the servers strictly past this position in their order.
        :param include_status: Whether to fill the status of each server.
        :param one: Returns one server for any filter.
        :returns: One server for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of servers.
        :raises NotFoundError: If one server is wanted and none matches.
        :raises MultipleFoundError: If one server is wanted and more than one matches.
        :raises ValidationError: If one server is wanted beside a limit or a cursor.
        """
        if key is not None:
            fields["key"] = key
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
        res = self._client.send("/opcua/server/retrieve", req, RetrieveResponse)
        return sole("OPC UA server", req, res.servers) if single else res.servers

    def browse(
        self,
        server: Key | Server,
        *,
        node_id: str = "",
        field: str = "",
        timeout: CrudeTimeSpan = 10,
    ) -> BrowseResult:
        """Lists the children of a node through the OPC UA scan task of the rack of
        the server.

        :param server: The server, or its key.
        :param node_id: The ID of the node to browse. Empty browses the Objects folder
            of the server.
        :param field: The member of the structure value of the node whose members to
            list.
        :param timeout: How long to wait for the Driver to answer.
        :returns: The children of the node.
        :raises NotFoundError: If the server does not exist, or if its rack has no OPC
            UA scan task.
        :raises RuntimeError: If the Driver cannot browse the node, or stops before
            it answers.
        :raises TimeoutError: If the Driver does not answer in time.
        :raises ValueError: If the client was built without the task client.
        """
        status, data = self._execute_scan_command(
            server,
            BROWSE_COMMAND_TYPE,
            {"node_id": node_id, "field": field},
            timeout,
        )
        warning = status.description if status.variant == VARIANT_WARNING else None
        return BrowseResult.model_validate(
            {
                "nodes": data.get("channels") or [],
                "truncated": data.get("truncated", False),
                "warning": warning,
            }
        )

    def browse_variables(
        self,
        server: Key | Server,
        *,
        node_id: str = "",
        timeout: CrudeTimeSpan = 30,
    ) -> BrowseVariablesResult:
        """Lists the variables under a node at any depth, through objects but not
        through variables, with the OPC UA scan task of the rack of the server.

        :param server: The server, or its key.
        :param node_id: The ID of the node to search under. Empty searches the Objects
            folder of the server.
        :param timeout: How long to wait for the Driver to answer.
        :returns: The variables under the node.
        :raises NotFoundError: If the server does not exist, or if its rack has no OPC
            UA scan task.
        :raises RuntimeError: If the Driver cannot search the node.
        :raises TimeoutError: If the Driver does not answer in time.
        :raises ValueError: If the client was built without the task client.
        """
        _, data = self._execute_scan_command(
            server, BROWSE_VARIABLES_COMMAND_TYPE, {"node_id": node_id}, timeout
        )
        return BrowseVariablesResult.model_validate(
            {
                "variables": data.get("channels") or [],
                "truncated": data.get("truncated", False),
                "skipped": data.get("skipped") or [],
            }
        )

    def _execute_scan_command(
        self,
        server: Key | Server,
        type_: str,
        args: dict[str, str],
        timeout: CrudeTimeSpan,
    ) -> tuple[task.Status, dict[str, Any]]:
        if self._tasks is None:
            raise ValueError(f"{type_} needs a client built with the task client")
        if not isinstance(server, Server):
            server = self.retrieve(server)
        scan = self._tasks.retrieve(type=SCAN_TYPE, rack=server.rack, one=True)
        status = scan.execute_command_sync(
            type_, args={"device": str(server.key), **args}, timeout=timeout
        )
        if status.variant == VARIANT_ERROR:
            raise RuntimeError(
                f"{status.message}: {status.description}"
                if status.description
                else status.message
            )
        data = status.details.data if status.details is not None else None
        if not isinstance(data, dict):
            raise RuntimeError(f"The Driver answered the {type_} command with no data")
        return status, data
