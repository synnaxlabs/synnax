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
from synnax.ethercat.slave.actions_gen import Action
from synnax.ethercat.slave.types_gen import (
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Slave,
    Where,
)
from synnax.util import (
    DeleteRequest,
    DispatchRequest,
    ReplaceRequest,
    request_where,
    returns_one,
    sole,
)
from x.lists import normalize

SET_CHANNEL = "sy_ethercat_slave_set"
DELETE_CHANNEL = "sy_ethercat_slave_delete"


class _CreateRequest(BaseModel):
    slaves: list[Slave]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    slaves: list[Slave] = Field(default_factory=list)


class Client:
    """Creates, retrieves, and deletes EtherCAT slaves in a Core."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(self, slaves: Slave, *, rename_if_taken: bool = ...) -> Slave: ...

    @overload
    def create(
        self, slaves: list[Slave], *, rename_if_taken: bool = ...
    ) -> list[Slave]: ...

    def create(
        self, slaves: Slave | list[Slave], *, rename_if_taken: bool = False
    ) -> Slave | list[Slave]:
        """Creates EtherCAT slaves.

        :param slaves: The slave to create, or a list of slaves.
        :param rename_if_taken: Whether a slave whose name is taken gets the first free
            number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created slave, or the list of created slaves.
        """
        res = self._client.send(
            "/ethercat/slave/create",
            _CreateRequest(slaves=normalize(slaves), rename_if_taken=rename_if_taken),
            _CreateResponse,
        )
        return res.slaves[0] if isinstance(slaves, Slave) else res.slaves

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Slave: ...

    @overload
    def retrieve(
        self,
        *,
        name: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Slave: ...

    @overload
    def retrieve(
        self,
        *,
        handle: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Slave: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
        **fields: Any,
    ) -> Slave: ...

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
    ) -> list[Slave]: ...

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
    ) -> Slave | list[Slave]:
        """Retrieves EtherCAT slaves. With no arguments, retrieves every slave.

        Each filter field (``key``, ``handle``, ``name``, ``serial``, ``vendor_id``,
        ``product_code``, ``master``, and ``rack``) takes a value, a list of values, or
        an operator, and a slave must match every field.

        :param key: Retrieves the one slave with this key.
        :param where: A filter tree that the slaves must also match.
        :param search_term: A fuzzy search term matched against slave names.
        :param order: Sorts the slaves. With no order, they come in no set order.
        :param limit: The maximum number of slaves to retrieve.
        :param after: Retrieves the slaves strictly past this position in their order.
        :param include_status: Whether to populate the status of each slave.
        :param one: Returns one slave for any filter.
        :returns: One slave for a plain ``key``, ``handle``, or ``name`` or when ``one``
            is set, otherwise a list of slaves.
        :raises NotFoundError: If one slave is wanted and none matches.
        :raises MultipleFoundError: If one slave is wanted and more than one matches.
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
        res = self._client.send("/ethercat/slave/retrieve", req, RetrieveResponse)
        return sole("EtherCAT slave", req, res.slaves) if single else res.slaves

    def dispatch(self, key: Key, actions: Action | list[Action]) -> None:
        """Applies actions to an EtherCAT slave, in order, in one transaction. Each
        action edits only its path, so fields that no action names keep their stored
        values.

        :param key: The key of the slave.
        :param actions: The actions to apply, such as ``ethercat.slave.set``. Paths
            take the snake_case form that the Core stores.
        :raises NotFoundError: If no slave has the key.
        :raises ValidationError: If an action fails, or the result is invalid.
        """
        req = DispatchRequest[Key, Action](key=key, actions=normalize(actions))
        self._client.send("/ethercat/slave/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes EtherCAT slaves. Each master keeps the deleted keys in its bus
        order.

        :param keys: The key of the slave to delete, or a list of keys.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/ethercat/slave/delete", req, Empty)

    def replace(self, key: Key, replacement: Key) -> None:
        """Gives a slave the hardware of another slave, then deletes the other one.

        Use it when a new unit takes the place of a broken one. The slave keeps its
        name, tasks, and channels. The Core first stops the tasks that run on the bus,
        and they stay stopped.

        :param key: The key of the slave to keep.
        :param replacement: The key of the slave whose hardware moves to the first.
        :raises NotFoundError: If either slave does not exist.
        :raises ValidationError: If the slaves differ in product or bus, or a task uses
            the replacement or does not stop in time.
        """
        self._client.send(
            "/ethercat/slave/replace",
            ReplaceRequest[Key](key=key, replacement=replacement),
            Empty,
        )
