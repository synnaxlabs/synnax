#  Copyright 2027 Synnax Labs, Inc.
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
from synnax.replication.policy import actions_gen
from synnax.replication.policy.types_gen import (
    Cursor,
    Key,
    Policy,
    RetrieveRequest,
    RetrieveResponse,
    Source,
    Where,
    WhereInput,
)
from synnax.replication.types_gen import AllSamples, Samples
from synnax.util import (
    DeleteRequest,
    DispatchRequest,
    request_where,
    returns_one,
    sole,
)
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    policies: list[Policy]


class _CreateResponse(BaseModel):
    policies: list[Policy]


class Client:
    """Client for creating, retrieving, editing, and deleting replication policies,
    which say what this Core keeps a copy of."""

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self,
        *,
        cores: Source | list[Source] | None = None,
        every: bool = False,
        samples: Samples | None = None,
    ) -> Policy: ...

    @overload
    def create(self, policies: Policy) -> Policy: ...

    @overload
    def create(self, policies: list[Policy]) -> list[Policy]: ...

    def create(
        self,
        policies: Policy | list[Policy] | None = None,
        *,
        cores: Source | list[Source] | None = None,
        every: bool = False,
        samples: Samples | None = None,
    ) -> Policy | list[Policy]:
        """Creates one or more replication policies. Each linked Core gets them once it
        is connected, and then starts to copy.

        :param policies: A single policy or a list of them. When omitted, a policy is
            created from the keyword arguments.
        :param cores: What to copy from which linked Core when ``policies`` is omitted.
        :param every: True to also copy everything of each linked Core that ``cores``
            does not name, also of one that is linked later, when ``policies`` is
            omitted.
        :param samples: In what detail the samples are copied when ``policies`` is
            omitted. None copies every sample.
        :returns: The created policy, or a list of policies when ``policies`` is a list.
        :raises ValidationError: If a policy names nothing to copy, or if another policy
            copies the same part of a Core.
        :raises AccessDeniedError: If the caller may not create policies and rules, or
            may not read every link and every sample.
        """
        is_single = not isinstance(policies, list)
        if policies is None:
            policies = Policy(
                every=every,
                cores=[] if cores is None else normalize(cores),
                samples=AllSamples() if samples is None else samples,
            )
        res = self._client.send(
            "/link/replication/policy/create",
            _CreateRequest(policies=normalize(policies)),
            _CreateResponse,
        )
        return res.policies[0] if is_single else res.policies

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        one: bool = ...,
    ) -> Policy: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        one: Literal[True],
    ) -> Policy: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        limit: int | None = ...,
        after: Cursor | None = ...,
        one: Literal[False] = ...,
    ) -> list[Policy]: ...

    def retrieve(
        self,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        limit: int | None = None,
        after: Cursor | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Policy | list[Policy]:
        """Retrieves replication policies. With no arguments, retrieves every policy.

        Each filter field takes a value, a list of values, or an operator, and a policy
        must match every field. A plain ``key`` returns one policy.

        :param key: Keeps policies with this key.
        :param and_: Keeps policies that match every filter in the list.
        :param or_: Keeps policies that match any filter in the list.
        :param not_: Keeps policies that do not match the filter.
        :param where: A filter tree that the policies must also match.
        :param keys: Keeps policies with one of these keys.
        :param limit: The maximum number of policies to retrieve.
        :param after: Retrieves the policies past this position: the key of the last
            policy of the page before.
        :param one: Returns one policy for any filter.
        :returns: One policy for a plain ``key`` or when ``one`` is set, otherwise a
            list of policies. The list leaves out keys that do not exist.
        :raises NotFoundError: If one policy is wanted and none matches.
        :raises MultipleFoundError: If one policy is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one policy is wanted
            beside a limit or a cursor.
        """
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            limit=limit,
            after=after,
        )
        res = self._client.send(
            "/link/replication/policy/retrieve", req, RetrieveResponse
        )
        return sole("replication policy", req, res.policies) if single else res.policies

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a replication policy, in order, in one transaction.

        :param key: The key of the policy.
        :param actions: The actions to apply, such as ``replication.policy.set``.
        :raises NotFoundError: If no policy has the key.
        :raises ValidationError: If an action is invalid.
        :raises AccessDeniedError: If the caller may not update policies and rules, or
            may not read every link and every sample.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/link/replication/policy/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes one or more replication policies. The linked Cores then stop to copy
        for them, and this Core keeps its copies. Deleting a policy that does not exist
        is not an error.

        :param keys: A single policy key or a list of keys to delete.
        :raises AccessDeniedError: If the caller may not delete policies and rules, or
            may not read every link and every sample.
        """
        self._client.send(
            "/link/replication/policy/delete",
            DeleteRequest[Key](keys=normalize(keys)),
            Empty,
        )
