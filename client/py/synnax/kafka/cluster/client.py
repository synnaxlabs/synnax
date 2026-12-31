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
from synnax.kafka.cluster import actions_gen
from synnax.kafka.cluster.types_gen import (
    Cluster,
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x.lists import normalize

SET_CHANNEL = "sy_kafka_cluster_set"
DELETE_CHANNEL = "sy_kafka_cluster_delete"


class _CreateRequest(BaseModel):
    clusters: list[Cluster]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    clusters: list[Cluster] = Field(default_factory=list)


class Client:
    """Creates, retrieves, edits, and deletes Kafka clusters in a Core."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(self, clusters: Cluster, *, rename_if_taken: bool = ...) -> Cluster: ...

    @overload
    def create(
        self, clusters: list[Cluster], *, rename_if_taken: bool = ...
    ) -> list[Cluster]: ...

    def create(
        self, clusters: Cluster | list[Cluster], *, rename_if_taken: bool = False
    ) -> Cluster | list[Cluster]:
        """Creates Kafka clusters. Use ``dispatch`` to edit a cluster that exists.

        :param clusters: The cluster to create, or a list of clusters.
        :param rename_if_taken: Whether a cluster whose name is taken gets the first
            free number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created cluster, or the list of created clusters.
        :raises ValidationError: If a cluster is invalid, its key exists, or it names a
            rack, secret, or certificate that does not exist.
        """
        res = self._client.send(
            "/kafka/cluster/create",
            _CreateRequest(
                clusters=normalize(clusters), rename_if_taken=rename_if_taken
            ),
            _CreateResponse,
        )
        return res.clusters[0] if isinstance(clusters, Cluster) else res.clusters

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Cluster: ...

    @overload
    def retrieve(
        self,
        *,
        name: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Cluster: ...

    @overload
    def retrieve(
        self,
        *,
        handle: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Cluster: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
        **fields: Any,
    ) -> Cluster: ...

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
    ) -> list[Cluster]: ...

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
    ) -> Cluster | list[Cluster]:
        """Retrieves Kafka clusters. With no arguments, retrieves every cluster.

        Each filter field (``key``, ``handle``, ``name``, and ``rack``) takes a value, a
        list of values, or an operator, and a cluster must match every field.

        :param key: Retrieves the one cluster with this key.
        :param where: A filter tree that the clusters must also match.
        :param search_term: A fuzzy search term matched against cluster names.
        :param order: Sorts the clusters. With no order, they come in no set order.
        :param limit: The maximum number of clusters to retrieve.
        :param after: Retrieves the clusters strictly past this position in their order.
        :param include_status: Whether to populate the status of each cluster.
        :param one: Returns one cluster for any filter.
        :returns: One cluster for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of clusters.
        :raises NotFoundError: If one cluster is wanted and none matches.
        :raises MultipleFoundError: If one cluster is wanted and more than one matches.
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
        res = self._client.send("/kafka/cluster/retrieve", req, RetrieveResponse)
        return sole("Kafka cluster", req, res.clusters) if single else res.clusters

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a Kafka cluster in one transaction. Paths take the
        snake_case field names of the cluster.

        :param key: The key of the cluster to edit.
        :param actions: The action to apply, or a list of actions applied in order.
        :raises NotFoundError: If no cluster has the given key.
        :raises ValidationError: If an action fails or the result is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/kafka/cluster/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes Kafka clusters with their statuses.

        :param keys: The key of the cluster to delete, or a list of keys.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/kafka/cluster/delete", req, Empty)

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves Kafka clusters into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the Kafka clusters into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/kafka/cluster/dispatch", keys, group)
