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
from synnax.sift.environment import actions_gen
from synnax.sift.environment.types_gen import (
    Cursor,
    Environment,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x.lists import normalize

SET_CHANNEL = "sy_sift_environment_set"
DELETE_CHANNEL = "sy_sift_environment_delete"


class _CreateRequest(BaseModel):
    environments: list[Environment]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    environments: list[Environment] = Field(default_factory=list)


class Client:
    """Creates, retrieves, edits, and deletes Sift environments in a Core."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self, environments: Environment, *, rename_if_taken: bool = ...
    ) -> Environment: ...

    @overload
    def create(
        self, environments: list[Environment], *, rename_if_taken: bool = ...
    ) -> list[Environment]: ...

    def create(
        self,
        environments: Environment | list[Environment],
        *,
        rename_if_taken: bool = False,
    ) -> Environment | list[Environment]:
        """Creates Sift environments.

        :param environments: The environment to create, or a list of environments.
        :param rename_if_taken: Whether an environment whose name is taken gets the
            first free number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created environment, or the list of created environments.
        :raises ValidationError: If an environment is invalid or its key exists, or if
            it names a rack that does not run Sift, a client certificate with no
            private key, or a file certificate or secret of another rack.
        """
        res = self._client.send(
            "/sift/environment/create",
            _CreateRequest(
                environments=normalize(environments), rename_if_taken=rename_if_taken
            ),
            _CreateResponse,
        )
        return (
            res.environments[0]
            if isinstance(environments, Environment)
            else res.environments
        )

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Environment: ...

    @overload
    def retrieve(
        self,
        *,
        name: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Environment: ...

    @overload
    def retrieve(
        self,
        *,
        handle: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Environment: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
        **fields: Any,
    ) -> Environment: ...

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
    ) -> list[Environment]: ...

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
    ) -> Environment | list[Environment]:
        """Retrieves Sift environments. With no arguments, retrieves every environment.

        Each filter field (``key``, ``handle``, ``name``, and ``rack``) takes a value, a
        list of values, or an operator, and an environment must match every field.

        :param key: Retrieves the one environment with this key.
        :param where: A filter tree that the environments must also match.
        :param search_term: A fuzzy search term matched against environment names.
        :param limit: The maximum number of environments to retrieve.
        :param order: The order of the environments. Defaults to no set order.
        :param after: Retrieves the environments past this position in the order: the
            key of the last environment of the page before, and its value of the order
            field.
        :param include_status: Whether to populate the status of each environment.
        :param one: Returns one environment for any filter.
        :returns: One environment for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of environments.
        :raises NotFoundError: If one environment is wanted and none matches.
        :raises MultipleFoundError: If one environment is wanted and more than one
            matches.
        :raises ValidationError: If one environment is wanted and ``limit`` or
            ``after`` is set.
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
        res = self._client.send("/sift/environment/retrieve", req, RetrieveResponse)
        return (
            sole("Sift environment", req, res.environments)
            if single
            else res.environments
        )

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a Sift environment in one transaction. Paths take the
        snake_case field names of the environment.

        :param key: The key of the environment to edit.
        :param actions: The action to apply, or a list of actions applied in order.
        :raises NotFoundError: If no environment has the given key.
        :raises ValidationError: If an action fails or the result is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/sift/environment/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes Sift environments with their statuses.

        :param keys: The key of the environment to delete, or a list of keys.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/sift/environment/delete", req, Empty)

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves Sift environments into a group, or out of their group when group is
        None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the Sift environments into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/sift/environment/dispatch", keys, group)
