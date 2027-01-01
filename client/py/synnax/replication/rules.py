#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from types import EllipsisType
from typing import Any, Literal, TypeAlias, overload

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax import channel, group, link, project
from synnax.exceptions import ValidationError
from synnax.replication import actions_gen
from synnax.replication.types_gen import (
    AllSamples,
    Cursor,
    Key,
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
    DispatchRequest,
    key_of,
    request_where,
    returns_one,
    sole,
)
from x import filter
from x.lists import normalize

Target: TypeAlias = project.Project | group.Group | channel.Channel | CrudeID
"""A project, a channel folder, or a channel whose samples a rule copies."""

_NO_TARGET = "A replication rule needs a target. None is the whole Core."


class _CreateRequest(BaseModel):
    rules: list[Rule]


class _CreateResponse(BaseModel):
    rules: list[Rule]


def _target_id(target: Target) -> ID:
    if isinstance(target, project.Project):
        return project.resource_id(key_of("project", target))
    if isinstance(target, group.Group):
        return group.resource_id(target.key)
    if isinstance(target, channel.Channel):
        key_of("channel", target)
        return target.resource_id
    return ID(target)


def _link_key(to: link.Link | link.Key) -> link.Key:
    return to.key if isinstance(to, link.Link) else to


def make_rule(
    to: link.Link | link.Key | None,
    target: Target | EllipsisType | None,
    except_: list[Target] | None,
    samples: Samples | None,
) -> Rule:
    """Makes the rule that the arguments of a create describe."""
    if to is None:
        raise ValidationError("A replication rule needs a link.")
    if isinstance(target, EllipsisType):
        raise ValidationError(_NO_TARGET)
    return Rule(
        link=_link_key(to),
        target=None if target is None else _target_id(target),
        except_=[_target_id(e) for e in except_ or []],
        samples=AllSamples() if samples is None else samples,
    )


def check_target(rule: Rule) -> None:
    """Raises a ValidationError when the rule does not say what it covers."""
    if "target" not in rule.model_fields_set:
        raise ValidationError(_NO_TARGET)


def _saved(rules: list[Rule]) -> list[Rule]:
    """Marks the target of each rule from the Core as set. The Core leaves it out for
    the whole Core, and a rule that forgets its target must not look the same."""
    for rule in rules:
        rule.model_fields_set.add("target")
    return rules


class RuleClient:
    """Client for creating, retrieving, editing, and deleting replication rules, which
    tell a Core what to copy to a linked Core."""

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self,
        *,
        to: link.Link | link.Key,
        target: Target | None,
        except_: list[Target] | None = None,
        samples: Samples | None = None,
    ) -> Rule: ...

    @overload
    def create(self, rules: Rule) -> Rule: ...

    @overload
    def create(self, rules: list[Rule]) -> list[Rule]: ...

    def create(
        self,
        rules: Rule | list[Rule] | None = None,
        *,
        to: link.Link | link.Key | None = None,
        target: Target | EllipsisType | None = ...,
        except_: list[Target] | None = None,
        samples: Samples | None = None,
    ) -> Rule | list[Rule]:
        """Creates one or more replication rules. The Core starts to copy at once.

        :param rules: A single rule or a list of them. When omitted, a rule is created
            from the keyword arguments.
        :param to: The link to the Core that gets the copies when ``rules`` is omitted.
        :param target: The project, channel folder, or channel whose samples the rule
            copies when ``rules`` is omitted. None is the whole Core. The rule nearest
            to a channel applies to it.
        :param except_: The projects, channel folders, and channels inside the target
            that the rule leaves out when ``rules`` is omitted.
        :param samples: In what detail the samples are copied when ``rules`` is
            omitted. None copies every sample.
        :returns: The created rule, or a list of rules when ``rules`` is a list.
        :raises ValidationError: If a rule does not set its target, if its link has a
            rule for the target, or if a target, a part that is left out, or the size
            of a group of samples is not valid.
        :raises AccessDeniedError: If the caller may not create rules, or may not read
            the link or the samples that a rule copies.
        """
        is_single = not isinstance(rules, list)
        if rules is None:
            rules = make_rule(to, target, except_, samples)
        records = normalize(rules)
        for record in records:
            check_target(record)
        res = self._client.send(
            "/link/replication/rule/create",
            _CreateRequest(rules=records),
            _CreateResponse,
        )
        made = _saved(res.rules)
        return made[0] if is_single else made

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        links: link.Key | list[link.Key] = ...,
        targets: Target | list[Target] = ...,
        has_target: bool = ...,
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
        has_target: bool = ...,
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
        has_target: bool = ...,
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
        :param has_target: Keeps only the rules with a target when True, and only the
            rules of the whole Core when False.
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
        if targets is not None and not isinstance(targets, list):
            targets = [targets]
        flat = Where(
            key=None if keys is None else filter.Set[Key](in_=keys),
            targets=None if targets is None else [_target_id(t) for t in targets],
        )
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            limit=limit,
            after=after,
        )
        res = self._client.send(
            "/link/replication/rule/retrieve", req, RetrieveResponse
        )
        rules = _saved(res.rules)
        return sole("replication rule", req, rules) if single else rules

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a replication rule, in order, in one transaction.

        :param key: The key of the rule.
        :param actions: The actions to apply, such as ``replication.set``.
        :raises NotFoundError: If no rule has the key.
        :raises ValidationError: If an action is invalid.
        :raises AccessDeniedError: If the caller may not update the rule, or may not
            read the samples that the rule copies.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/link/replication/rule/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes one or more replication rules. The next nearest rule of each channel
        then applies. The other Core keeps its copies. Deleting a rule that does not
        exist is not an error.

        :param keys: A single rule key or a list of keys to delete.
        :raises AccessDeniedError: If the caller may not delete the rules, or may not
            read the samples that a rule copies.
        """
        self._client.send(
            "/link/replication/rule/delete",
            DeleteRequest[Key](keys=normalize(keys)),
            Empty,
        )
