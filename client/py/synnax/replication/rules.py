#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, Literal, TypeAlias, overload
from uuid import uuid4

from freighter import Empty, UnaryClient
from synnax import channel, group, link, project
from synnax.exceptions import ValidationError
from synnax.replication.types_gen import (
    AllSamples,
    Cursor,
    Key,
    PolicyKey,
    RetrieveRequest,
    RetrieveResponse,
    Rule,
    Samples,
    Where,
    WhereInput,
)
from synnax.resource import ID, CrudeID
from synnax.util import (
    DeleteRequest,
    key_of,
    request_where,
    returns_one,
    sole,
)
from x import filter
from x.lists import normalize

Target: TypeAlias = project.Project | group.Group | channel.Channel | CrudeID
"""A project, a channel folder, or a channel whose samples a rule copies."""


def _target_id(target: Target) -> ID:
    if isinstance(target, project.Project):
        return project.resource_id(key_of("project", target))
    if isinstance(target, group.Group):
        return group.resource_id(target.key)
    if isinstance(target, channel.Channel):
        key_of("channel", target)
        return target.resource_id
    return ID(target)


def _target_ids(targets: Target | list[Target] | None) -> list[ID]:
    if targets is None:
        return []
    if not isinstance(targets, list):
        targets = [targets]
    return [_target_id(t) for t in targets]


def _link_key(to: link.Link | link.Key) -> link.Key:
    return to.key if isinstance(to, link.Link) else to


def make_rule(
    to: link.Link | link.Key | None,
    targets: Target | list[Target] | None,
    everything: bool,
    except_: list[Target] | None,
    samples: Samples | None,
    policy: PolicyKey | None,
) -> Rule:
    """Makes the rule that the arguments of a preview describe."""
    if to is None:
        raise ValidationError("A replication rule needs a link.")
    return Rule(
        link=_link_key(to),
        everything=everything,
        targets=_target_ids(targets),
        except_=_target_ids(except_),
        samples=AllSamples() if samples is None else samples,
        policy=uuid4() if policy is None else policy,
    )


class RuleClient:
    """Client for retrieving and deleting replication rules, which tell a Core what to
    copy to a linked Core. Only a replication policy of that linked Core makes or
    changes a rule."""

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        links: link.Key | list[link.Key] = ...,
        targets: Target | list[Target] = ...,
        everything: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        one: bool = ...,
    ) -> Rule: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        links: link.Key | list[link.Key] = ...,
        targets: Target | list[Target] = ...,
        everything: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        one: Literal[True],
    ) -> Rule: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        links: link.Key | list[link.Key] = ...,
        targets: Target | list[Target] = ...,
        everything: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        limit: int | None = ...,
        after: Cursor | None = ...,
        one: Literal[False] = ...,
    ) -> list[Rule]: ...

    def retrieve(
        self,
        *,
        targets: Target | list[Target] | None = None,
        where: Where | None = None,
        keys: list[Key] | None = None,
        limit: int | None = None,
        after: Cursor | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Rule | list[Rule]:
        """Retrieves replication rules. With no arguments, retrieves every rule.

        Each filter field takes a value, a list of values, or an operator, and a rule
        must match every field. A plain ``key`` returns one rule.

        :param key: Keeps rules with this key.
        :param links: Keeps the rules of these links.
        :param targets: Keeps the rules of these projects, channel folders, and
            channels. A rule of a folder above a target does not match.
        :param everything: Keeps only the rules that copy everything when True, and only
            the others when False.
        :param and_: Keeps rules that match every filter in the list.
        :param or_: Keeps rules that match any filter in the list.
        :param not_: Keeps rules that do not match the filter.
        :param where: A filter tree that the rules must also match.
        :param keys: Keeps rules with one of these keys.
        :param limit: The maximum number of rules to retrieve.
        :param after: Retrieves the rules past this position: the key of the last rule
            of the page before.
        :param one: Returns one rule for any filter.
        :returns: One rule for a plain ``key`` or when ``one`` is set, otherwise a list
            of rules. The list leaves out keys that do not exist.
        :raises NotFoundError: If one rule is wanted and none matches.
        :raises MultipleFoundError: If one rule is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one rule is wanted
            beside a limit or a cursor.
        """
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(
            key=None if keys is None else filter.Set[Key](in_=keys),
            targets=None if targets is None else _target_ids(targets),
        )
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            limit=limit,
            after=after,
        )
        res = self._client.send(
            "/link/replication/rule/retrieve", req, RetrieveResponse
        )
        return sole("replication rule", req, res.rules) if single else res.rules

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes one or more replication rules. The next nearest rule of each channel
        then applies. The other Core keeps its copies, and its policy makes the rule
        again only when a person saves the policy. Deleting a rule that does not exist
        is not an error.

        :param keys: A single rule key or a list of keys to delete.
        :raises AccessDeniedError: If the caller may not delete the rules, or may not
            read the samples that a rule copies.
        """
        self._client.send(
            "/link/replication/rule/delete",
            DeleteRequest[Key](keys=normalize(keys)),
            Empty,
        )
