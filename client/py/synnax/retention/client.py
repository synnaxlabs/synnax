#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence
from types import EllipsisType
from typing import Any, Literal, TypeAlias, overload

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax import channel, group, project
from synnax.exceptions import ValidationError
from synnax.resource import ID, CrudeID
from synnax.retention import actions_gen
from synnax.retention.types_gen import (
    Cursor,
    Key,
    Preview,
    Protection,
    RetrieveRequest,
    RetrieveResponse,
    Rule,
    Where,
    WhereInput,
)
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
from x.telem import CrudeTimeSpan, TimeSpan

Target: TypeAlias = project.Project | group.Group | channel.Channel | CrudeID
"""A project, a channel folder, or a channel whose data a rule covers."""

_NO_TARGET = "A retention rule needs a target. None is the whole Core."


class _CreateRequest(BaseModel):
    rules: list[Rule]


class _CreateResponse(BaseModel):
    rules: list[Rule]


class _PreviewRequest(BaseModel):
    rule: Rule


class _AppliedRequest(BaseModel):
    keys: list[channel.Key]


class _Applied(BaseModel):
    rule: Rule
    channels: list[channel.Key]


class _AppliedResponse(BaseModel):
    applied: list[_Applied]


def _target_id(target: Target) -> ID:
    if isinstance(target, project.Project):
        return project.resource_id(key_of("project", target))
    if isinstance(target, group.Group):
        return group.resource_id(target.key)
    if isinstance(target, channel.Channel):
        key_of("channel", target)
        return target.resource_id
    return ID(target)


def _create_rule(
    target: Target | EllipsisType | None,
    keep: CrudeTimeSpan | None,
    keep_longer: list[Protection] | None,
) -> Rule:
    if isinstance(target, EllipsisType):
        raise ValidationError(_NO_TARGET)
    return Rule(
        target=None if target is None else _target_id(target),
        keep=None if keep is None else TimeSpan(keep),
        keep_longer=[Protection()] if keep_longer is None else keep_longer,
    )


def _with_ranges_kept(rule: Rule) -> Rule:
    """Keeps the data inside ranges forever when the rule does not say how long."""
    if "keep_longer" in rule.model_fields_set:
        return rule
    return rule.model_copy(update={"keep_longer": [Protection()]})


def _saved(rules: list[Rule]) -> list[Rule]:
    """Marks the target of each rule from the Core as set. The Core leaves it out for
    the whole Core, and a rule that forgets its target must not look the same."""
    for rule in rules:
        rule.model_fields_set.add("target")
    return rules


class Client:
    """Client for creating, retrieving, editing, and deleting retention rules in a Core.

    A retention rule tells the Core how long to keep the telemetry of a channel, a
    channel folder, a project, or the whole Core. The Core deletes older data on its
    own.
    """

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self,
        *,
        target: Target | None,
        keep: CrudeTimeSpan | None = None,
        keep_longer: list[Protection] | None = None,
    ) -> Rule: ...

    @overload
    def create(self, rules: Rule) -> Rule: ...

    @overload
    def create(self, rules: list[Rule]) -> list[Rule]: ...

    def create(
        self,
        rules: Rule | list[Rule] | None = None,
        *,
        target: Target | EllipsisType | None = ...,
        keep: CrudeTimeSpan | None = None,
        keep_longer: list[Protection] | None = None,
    ) -> Rule | list[Rule]:
        """Creates one or more retention rules. A rule starts to delete 24 hours after
        its create.

        A rule that does not set ``keep_longer`` keeps the data inside ranges forever.

        :param rules: A single rule or a list of them. When omitted, a rule is created
            from the ``target``, ``keep``, and ``keep_longer`` keyword arguments.
        :param target: The project, channel folder, or channel whose data the rule
            covers when ``rules`` is omitted. None is the whole Core. The rule
            nearest to a channel applies to it.
        :param keep: How long the rule keeps data when ``rules`` is omitted, at least
            one hour. None keeps it forever.
        :param keep_longer: The data inside ranges that the rule keeps longer when
            ``rules`` is omitted. An empty list keeps no range longer.
        :returns: The created rule, or a list of rules when ``rules`` is a list.
        :raises ValidationError: If a rule does not set its target, if a time is under
            one hour, or if a target already has a rule.
        :raises AccessDeniedError: If the caller may not create rules, or may not delete
            the samples that a rule deletes.
        """
        is_single = not isinstance(rules, list)
        if rules is None:
            rules = _create_rule(target, keep, keep_longer)
        records = normalize(rules)
        if any("target" not in r.model_fields_set for r in records):
            raise ValidationError(_NO_TARGET)
        req = _CreateRequest(rules=[_with_ranges_kept(r) for r in records])
        res = self._client.send("/retention/rule/create", req, _CreateResponse)
        made = _saved(res.rules)
        return made[0] if is_single else made

    @overload
    def preview(self, rule: Rule) -> Preview: ...

    @overload
    def preview(
        self,
        *,
        target: Target | None,
        keep: CrudeTimeSpan | None = None,
        keep_longer: list[Protection] | None = None,
    ) -> Preview: ...

    def preview(
        self,
        rule: Rule | None = None,
        *,
        target: Target | EllipsisType | None = ...,
        keep: CrudeTimeSpan | None = None,
        keep_longer: list[Protection] | None = None,
    ) -> Preview:
        """Returns what a retention rule would delete and keep. It saves and deletes
        nothing. Takes the same arguments as ``create``, for one rule.

        :param rule: The rule to preview, saved or not. It takes the place of the rule
            that its target has, if any. When omitted, a rule is made from the
            ``target``, ``keep``, and ``keep_longer`` keyword arguments.
        :param target: The project, channel folder, or channel whose data the rule
            covers when ``rule`` is omitted. None is the whole Core.
        :param keep: How long the rule keeps data when ``rule`` is omitted, at least one
            hour. None keeps it forever.
        :param keep_longer: The data inside ranges that the rule keeps longer when
            ``rule`` is omitted. An empty list keeps no range longer.
        :returns: The space that the rule deletes and gives back when it starts, or now
            when it has started, and what its ``keep_longer`` keeps.
        :raises ValidationError: If ``rule`` and ``target`` are both omitted, if
            ``rule`` does not set its target, or if a time is under one hour.
        :raises NotFoundError: If the target does not exist.
        :raises AccessDeniedError: If the caller may not delete the samples that the
            rule deletes.
        """
        if rule is None:
            rule = _create_rule(target, keep, keep_longer)
        elif "target" not in rule.model_fields_set:
            raise ValidationError(_NO_TARGET)
        req = _PreviewRequest(rule=_with_ranges_kept(rule))
        return self._client.send("/retention/rule/preview", req, Preview)

    def applied(
        self,
        channels: channel.Key
        | channel.Channel
        | Sequence[channel.Key | channel.Channel],
    ) -> dict[channel.Key, Rule]:
        """Returns the retention rule that applies to each channel: its own, or else
        that of its folder, of a folder above, of its project, or of the whole Core. The
        ``target`` of the rule tells where it comes from.

        :param channels: A channel or its key, or a list of them.
        :returns: The rule of each channel by the key of the channel. A channel with no
            rule and a virtual channel, which stores no data, are absent.
        :raises NotFoundError: If a channel does not exist.
        :raises AccessDeniedError: If the caller may not read a channel.
        """
        crude = channels if isinstance(channels, Sequence) else [channels]
        keys = [
            key_of("channel", c) if isinstance(c, channel.Channel) else c for c in crude
        ]
        res = self._client.send(
            "/retention/rule/applied", _AppliedRequest(keys=keys), _AppliedResponse
        )
        _saved([a.rule for a in res.applied])
        return {key: a.rule for a in res.applied for key in a.channels}

    @overload
    def retrieve(
        self,
        *,
        key: Key,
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
        """Retrieves retention rules. With no arguments, retrieves every rule.

        Each filter field takes a value, a list of values, or an operator, and a rule
        must match every field. A plain ``key`` returns one rule.

        :param key: Keeps rules with this key.
        :param targets: Keeps the rules of these projects, channel folders, and
            channels. A rule of a folder above a target does not match.
        :param has_target: Keeps only the rules with a target when True, and only the
            rule of the whole Core when False.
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
        res = self._client.send("/retention/rule/retrieve", req, RetrieveResponse)
        rules = _saved(res.rules)
        return sole("retention rule", req, rules) if single else rules

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a retention rule, in order, in one transaction. When they
        make a time of the rule shorter, the rule waits 24 hours before it deletes.

        :param key: The key of the rule.
        :param actions: The actions to apply, such as ``retention.set``.
        :raises NotFoundError: If no rule has the key.
        :raises ValidationError: If an action is invalid.
        :raises AccessDeniedError: If the caller may not update the rule, or may not
            delete the samples that the rule deletes.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/retention/rule/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes one or more retention rules. The next nearest rule of each channel
        then applies, or the Core keeps the data when there is none. Deleting a rule
        that does not exist is not an error.

        :param keys: A single rule key or a list of keys to delete.
        :raises AccessDeniedError: If the caller may not delete the rules, or may not
            delete the samples that a rule deletes.
        """
        self._client.send(
            "/retention/rule/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )
