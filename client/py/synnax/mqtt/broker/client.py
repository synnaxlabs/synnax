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
from synnax.mqtt.broker import actions_gen
from synnax.mqtt.broker.types_gen import (
    Broker,
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x.lists import normalize

SET_CHANNEL = "sy_mqtt_broker_set"
DELETE_CHANNEL = "sy_mqtt_broker_delete"


class _CreateRequest(BaseModel):
    brokers: list[Broker]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    brokers: list[Broker] = Field(default_factory=list)


class Client:
    """Creates, retrieves, edits, and deletes MQTT brokers in a Core."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(self, brokers: Broker, *, rename_if_taken: bool = ...) -> Broker: ...

    @overload
    def create(
        self, brokers: list[Broker], *, rename_if_taken: bool = ...
    ) -> list[Broker]: ...

    def create(
        self, brokers: Broker | list[Broker], *, rename_if_taken: bool = False
    ) -> Broker | list[Broker]:
        """Creates MQTT brokers. Use ``dispatch`` to edit a broker that exists.

        :param brokers: The broker to create, or a list of brokers.
        :param rename_if_taken: Whether a broker whose name is taken gets the first free
            number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created broker, or the list of created brokers.
        :raises ValidationError: If a broker is invalid, its key exists, or it names a
            rack, secret, or certificate that does not exist.
        """
        res = self._client.send(
            "/mqtt/broker/create",
            _CreateRequest(brokers=normalize(brokers), rename_if_taken=rename_if_taken),
            _CreateResponse,
        )
        return res.brokers[0] if isinstance(brokers, Broker) else res.brokers

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Broker: ...

    @overload
    def retrieve(
        self,
        *,
        name: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Broker: ...

    @overload
    def retrieve(
        self,
        *,
        handle: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Broker: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
        **fields: Any,
    ) -> Broker: ...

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
    ) -> list[Broker]: ...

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
    ) -> Broker | list[Broker]:
        """Retrieves MQTT brokers. With no arguments, retrieves every broker.

        Each filter field (``key``, ``handle``, ``name``, and ``rack``) takes a value, a
        list of values, or an operator, and a broker must match every field.

        :param key: Retrieves the one broker with this key.
        :param where: A filter tree that the brokers must also match.
        :param search_term: A fuzzy search term matched against broker names.
        :param order: Sorts the brokers. With no order, they come in no set order.
        :param limit: The maximum number of brokers to retrieve.
        :param after: Retrieves the brokers strictly past this position in their order.
        :param include_status: Whether to populate the status of each broker.
        :param one: Returns one broker for any filter.
        :returns: One broker for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of brokers.
        :raises NotFoundError: If one broker is wanted and none matches.
        :raises MultipleFoundError: If one broker is wanted and more than one matches.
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
        res = self._client.send("/mqtt/broker/retrieve", req, RetrieveResponse)
        return sole("MQTT broker", req, res.brokers) if single else res.brokers

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to an MQTT broker in one transaction. Paths take the
        snake_case field names of the broker.

        :param key: The key of the broker to edit.
        :param actions: The action to apply, or a list of actions applied in order.
        :raises NotFoundError: If no broker has the given key.
        :raises ValidationError: If an action fails or the result is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/mqtt/broker/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes MQTT brokers with their statuses.

        :param keys: The key of the broker to delete, or a list of keys.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/mqtt/broker/delete", req, Empty)

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves MQTT brokers into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the MQTT brokers into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/mqtt/broker/dispatch", keys, group)
