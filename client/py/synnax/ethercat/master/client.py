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
from synnax.ethercat.master.actions_gen import Action
from synnax.ethercat.master.types_gen import (
    Cursor,
    Key,
    Master,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
)
from synnax.group import member as group_member
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x.lists import normalize

SET_CHANNEL = "sy_ethercat_master_set"
DELETE_CHANNEL = "sy_ethercat_master_delete"


class _CreateRequest(BaseModel):
    masters: list[Master]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    masters: list[Master] = Field(default_factory=list)


class Client:
    """Creates, retrieves, edits, and deletes EtherCAT masters in a Core."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(self, masters: Master, *, rename_if_taken: bool = ...) -> Master: ...

    @overload
    def create(
        self, masters: list[Master], *, rename_if_taken: bool = ...
    ) -> list[Master]: ...

    def create(
        self, masters: Master | list[Master], *, rename_if_taken: bool = False
    ) -> Master | list[Master]:
        """Creates EtherCAT masters.

        :param masters: The master to create, or a list of masters.
        :param rename_if_taken: Whether a master whose name is taken gets the first free
            number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created master, or the list of created masters.
        """
        res = self._client.send(
            "/ethercat/master/create",
            _CreateRequest(masters=normalize(masters), rename_if_taken=rename_if_taken),
            _CreateResponse,
        )
        return res.masters[0] if isinstance(masters, Master) else res.masters

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Master: ...

    @overload
    def retrieve(
        self,
        *,
        name: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Master: ...

    @overload
    def retrieve(
        self,
        *,
        handle: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Master: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
        **fields: Any,
    ) -> Master: ...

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
    ) -> list[Master]: ...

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
    ) -> Master | list[Master]:
        """Retrieves EtherCAT masters. With no arguments, retrieves every master.

        Each filter field (``key``, ``handle``, ``name``, ``interface``, and ``rack``)
        takes a value, a list of values, or an operator, and a master must match every
        field.

        :param key: Retrieves the one master with this key.
        :param where: A filter tree that the masters must also match.
        :param search_term: A fuzzy search term matched against master names.
        :param order: Sorts the masters. With no order, they come in no set order.
        :param limit: The maximum number of masters to retrieve.
        :param after: Retrieves the masters strictly past this position in their order.
        :param include_status: Whether to populate the status of each master.
        :param one: Returns one master for any filter.
        :returns: One master for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of masters.
        :raises NotFoundError: If one master is wanted and none matches.
        :raises MultipleFoundError: If one master is wanted and more than one matches.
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
        res = self._client.send("/ethercat/master/retrieve", req, RetrieveResponse)
        return sole("EtherCAT master", req, res.masters) if single else res.masters

    def dispatch(self, key: Key, actions: Action | list[Action]) -> None:
        """Applies actions to an EtherCAT master, in order, in one transaction. Each
        action edits only its path, so fields that no action names keep their stored
        values.

        :param key: The key of the master.
        :param actions: The actions to apply, such as ``ethercat.master.set``. Paths
            take the snake_case form that the Core stores.
        :raises NotFoundError: If no master has the key.
        :raises ValidationError: If an action fails, or the result is invalid.
        """
        req = DispatchRequest[Key, Action](key=key, actions=normalize(actions))
        self._client.send("/ethercat/master/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes EtherCAT masters. The slaves on their buses are deleted with them.

        :param keys: The key of the master to delete, or a list of keys.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/ethercat/master/delete", req, Empty)

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves EtherCAT masters into a group, or out of their group when group is
        None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the EtherCAT masters into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/ethercat/master/dispatch", keys, group)
