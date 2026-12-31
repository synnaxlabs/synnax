#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence
from typing import Any, Literal, overload
from uuid import uuid4

from pydantic import BaseModel, Field

from freighter import Empty, UnaryClient
from synnax import channel, group as group_, project as project_
from synnax.calculation import actions_gen
from synnax.calculation.types_gen import (
    Calculation,
    Cursor,
    Key,
    Operation,
    RetrieveRequest,
    RetrieveResponse,
    Where,
    WhereInput,
)
from synnax.util import (
    DeleteRequest,
    DispatchRequest,
    request_where,
    returns_one,
    sole,
)
from x import filter
from x.lists import normalize


class _Input(BaseModel):
    calculation: Calculation
    handle: str = ""
    name: str = ""
    group: group_.Key | None = None
    description: str = ""
    project: project_.Key | None = None


class CreateInput(BaseModel):
    """A calculation to create. Set output for an existing virtual channel, or handle
    or name for a new one. Only a new output takes a group, a description, and a
    project.
    """

    key: Key = Field(default_factory=uuid4)
    expression: str
    output: channel.Key | None = None
    handle: str = ""
    name: str = ""
    group: group_.Key | None = None
    description: str = ""
    operations: list[Operation] = Field(default_factory=list)
    primary: channel.Key | None = None
    project: project_.Key | None = None

    def _input(self) -> _Input:
        return _Input(
            calculation=Calculation(
                key=self.key,
                output=self.output or 0,
                expression=self.expression,
                operations=self.operations,
                primary=self.primary,
            ),
            handle=self.handle,
            name=self.name,
            group=self.group,
            description=self.description,
            project=self.project,
        )


class _CreateRequest(BaseModel):
    calculations: list[_Input]


class _CreateResponse(BaseModel):
    calculations: list[Calculation]


class Client:
    """Client for creating, retrieving, changing, and deleting calculations in a
    Core."""

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self,
        *,
        output: channel.Key,
        expression: str,
        operations: list[Operation] | None = None,
        primary: channel.Key | None = None,
    ) -> Calculation: ...

    @overload
    def create(
        self,
        *,
        expression: str,
        name: str = ...,
        handle: str = ...,
        group: group_.Key | None = None,
        description: str = "",
        operations: list[Operation] | None = None,
        primary: channel.Key | None = None,
        project: project_.Key | None = None,
    ) -> Calculation: ...

    @overload
    def create(self, calculations: Calculation | CreateInput) -> Calculation: ...

    @overload
    def create(
        self, calculations: Sequence[Calculation | CreateInput]
    ) -> list[Calculation]: ...

    def create(
        self,
        calculations: Calculation
        | CreateInput
        | Sequence[Calculation | CreateInput]
        | None = None,
        *,
        output: channel.Key | None = None,
        name: str = "",
        handle: str = "",
        group: group_.Key | None = None,
        description: str = "",
        expression: str | None = None,
        operations: list[Operation] | None = None,
        primary: channel.Key | None = None,
        project: project_.Key | None = None,
    ) -> Calculation | list[Calculation]:
        """Creates one or more calculations in one transaction. If any input fails,
        the Core creates none of the calculations or their new outputs.

        :param calculations: A calculation, a create input or a sequence of both.
            Each input can name a new output or specify an existing virtual channel.
            When omitted, one calculation is created from the keyword arguments.
        :param output: The virtual channel that the calculation writes, when
            ``calculations`` is omitted. Without it, the Core makes one, typed by the
            expression, from ``name``, ``handle``, or both.
        :param name: The name of the new output: free text that people read.
        :param handle: What paths and Arc programs name the new output by. When it is
            empty, the Core makes one from ``name``.
        :param group: The group to create the new output in, if any. Pass it only for
            a new output.
        :param description: What the new output holds, if anything. Pass it only for a
            new output.
        :param expression: The Arc expression that computes each output sample.
        :param operations: The operations applied to the computed samples, in order.
        :param primary: The channel that the expression reads whose samples time the
            output.
        :param project: The project to create the new output at the top of. The
            expression reads paths in it. With neither a project nor a group, the output
            is global. Pass it only for a new output.
        :returns: The created calculation, or a list in input order for a sequence.
        :raises ValidationError: If an input names no output, if ``name``, ``handle``,
            ``group``, ``description``, or ``project`` is given with ``output``, if a
            calculation is not valid, or if its output stores its samples or has another
            writer.
        :raises NotFoundError: If an output does not exist.
        :raises AccessDenied: If the caller cannot read the data of a channel that a
            calculation reads, directly or through another calculation.
        """
        if calculations is None:
            calculations = CreateInput(
                output=output,
                expression=expression or "",
                operations=operations or [],
                primary=primary,
                handle=handle,
                name=name,
                group=group,
                description=description,
                project=project,
            )
        if isinstance(calculations, Sequence):
            items = calculations
            single = False
        else:
            items = [calculations]
            single = True
        inputs = [
            _Input(calculation=c) if isinstance(c, Calculation) else c._input()
            for c in items
        ]
        req = _CreateRequest(calculations=inputs)
        res = self._client.send("/calculation/create", req, _CreateResponse)
        return res.calculations[0] if single else res.calculations

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        output: filter.SetInput[channel.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Calculation: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        output: filter.SetInput[channel.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        include_status: bool = ...,
        one: Literal[True],
    ) -> Calculation: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        output: filter.SetInput[channel.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        include_status: bool = ...,
        limit: int | None = ...,
        after: Cursor | None = ...,
        one: Literal[False] = ...,
    ) -> list[Calculation]: ...

    def retrieve(
        self,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        include_status: bool = False,
        limit: int | None = None,
        after: Cursor | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Calculation | list[Calculation]:
        """Retrieves calculations from the Core. With no arguments, retrieves every
        calculation that the client can retrieve. The client can retrieve a
        calculation only when it can retrieve the calculation, its output, and every
        channel that it reads.

        :param key: Keeps calculations with this key.
        :param output: Keeps calculations that write this channel.
        :param and_: Keeps calculations that match every filter in the list.
        :param or_: Keeps calculations that match any filter in the list.
        :param not_: Keeps calculations that do not match the filter.
        :param where: A filter tree that the calculations must also match.
        :param keys: Keeps calculations with one of these keys.
        :param include_status: Includes the status of each calculation.
        :param limit: The maximum number of calculations to retrieve.
        :param after: Retrieves the calculations past this key.
        :param one: Returns one calculation for any filter.
        :returns: One calculation for a plain ``key`` or when ``one`` is set,
            otherwise a list of them.
        :raises NotFoundError: If one calculation is wanted and none matches.
        :raises MultipleFoundError: If one calculation is wanted and more than one
            matches.
        """
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            limit=limit,
            after=after,
            include_status=include_status,
        )
        res = self._client.send("/calculation/retrieve", req, RetrieveResponse)
        return (
            sole("calculation", req, res.calculations) if single else res.calculations
        )

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a calculation, in order, in one transaction.

        :param key: The key of the calculation.
        :param actions: The actions to apply, such as a ``set_expression``.
        :raises NotFoundError: If no calculation has the given key.
        :raises ValidationError: If an action is invalid or the result is not valid.
        :raises AccessDenied: If the caller cannot read the data of a channel that the
            calculation reads after the actions, directly or through another
            calculation.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/calculation/dispatch", req, Empty)

    def set_expression(self, key: Key, expression: str) -> None:
        """Sets the expression of a calculation. The Core infers the data type of its
        output from the new expression.

        :param key: The key of the calculation.
        :param expression: The new expression.
        :raises NotFoundError: If no calculation has the given key.
        :raises ValidationError: If the expression is empty or does not compile.
        :raises AccessDenied: If the caller cannot retrieve the calculation, or a
            channel that the new expression reads.
        """
        payload = actions_gen.SetExpressionPayload(expression=expression)
        self.dispatch(key, actions_gen.set_expression(payload))

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes one or more calculations. Deleting a calculation that does not
        exist is not an error. The output of each one stays as a channel with no
        producer.

        :param keys: A single key or a list of keys to delete.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/calculation/delete", req, Empty)
