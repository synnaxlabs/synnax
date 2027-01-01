#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from datetime import UTC, date, datetime
from typing import Any, Literal, overload

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax import project as project_
from synnax.exceptions import ValidationError
from synnax.scale import actions_gen
from synnax.scale.types_gen import (
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Scale,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import curve as curve_, filter, telem
from x.lists import normalize


def _utc_day(value: date | telem.CrudeTimestamp | None) -> telem.Timestamp | None:
    """:returns: midnight UTC of a day on record. A date and a datetime give the day
    that they name, and any other timestamp gives its day in UTC.
    """
    if value is None:
        return None
    if not isinstance(value, date):
        ns = int(telem.Timestamp(value))
        return telem.Timestamp(ns - ns % int(telem.TimeSpan.DAY))
    return telem.Timestamp(datetime(value.year, value.month, value.day, tzinfo=UTC))


class _CreateRequest(BaseModel):
    scales: list[Scale]
    rename_if_taken: bool = False


_CreateResponse = _CreateRequest


class Client:
    """Client for creating, retrieving, changing, and deleting scales in a Core."""

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self,
        *,
        name: str,
        curve: curve_.Curve,
        raw_unit: str = ...,
        scaled_unit: str = ...,
        serial_number: str = ...,
        calibrated: date | telem.CrudeTimestamp | None = ...,
        due: date | telem.CrudeTimestamp | None = ...,
        project: project_.Key | None = ...,
        rename_if_taken: bool = ...,
    ) -> Scale: ...

    @overload
    def create(
        self,
        scales: Scale,
        *,
        rename_if_taken: bool = ...,
    ) -> Scale: ...

    @overload
    def create(
        self,
        scales: list[Scale],
        *,
        rename_if_taken: bool = ...,
    ) -> list[Scale]: ...

    def create(
        self,
        scales: Scale | list[Scale] | None = None,
        *,
        name: str | None = None,
        curve: curve_.Curve | None = None,
        raw_unit: str = "",
        scaled_unit: str = "",
        serial_number: str = "",
        calibrated: date | telem.CrudeTimestamp | None = None,
        due: date | telem.CrudeTimestamp | None = None,
        project: project_.Key | None = None,
        rename_if_taken: bool = False,
    ) -> Scale | list[Scale]:
        """Creates one or more scales.

        :param scales: A single scale or a list of them. When omitted, a scale is
            created from the keyword arguments.
        :param name: The name of the scale. Each parameter from here to ``project``
            applies only when ``scales`` is omitted.
        :param curve: The curve that turns a raw reading into a scaled value, such as
            ``synnax.curve.map((0.5, 4.5), (0, 500))``.
        :param raw_unit: The unit of the raw readings that the scale takes, such as V.
        :param scaled_unit: The unit of the scaled values that the scale gives, such as
            psi.
        :param serial_number: The serial number of the sensor.
        :param calibrated: The day of the last calibration, such as
            ``date(2026, 3, 3)``. A timestamp gives its day in UTC.
        :param due: The day when the next calibration is due, read the same way.
        :param project: The key of the project that holds the scale. When None, the
            scale is global.
        :param rename_if_taken: Whether a scale whose name is taken gets the first free
            number, such as ``"PT-104 (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created scale, or a list of them when ``scales`` is a list.
        :raises ValidationError: If ``scales`` is omitted with no ``name`` or no
            ``curve``, or if a scale with a given key already exists.
        """
        is_single = not isinstance(scales, list)
        if scales is None:
            if name is None or curve is None:
                raise ValidationError("A scale needs a name and a curve.")
            scales = Scale(
                name=name,
                raw_unit=raw_unit,
                scaled_unit=scaled_unit,
                curve=curve,
                serial_number=serial_number,
                calibrated=_utc_day(calibrated),
                due=_utc_day(due),
                project=project,
            )
        req = _CreateRequest(scales=normalize(scales), rename_if_taken=rename_if_taken)
        res = self._client.send("/scale/create", req, _CreateResponse)
        return res.scales[0] if is_single else res.scales

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: bool = ...,
    ) -> Scale: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: str,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: bool = ...,
    ) -> Scale: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        name: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: bool = ...,
    ) -> Scale: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        names: list[str] | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: Literal[True],
    ) -> Scale: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        name: list[str] | filter.StringDict | filter.String = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        names: list[str] | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        order: Order | None = ...,
        after: Cursor | None = ...,
        include_uses: bool = ...,
        one: Literal[False] = ...,
    ) -> list[Scale]: ...

    def retrieve(
        self,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        names: list[str] | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        include_uses: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Scale | list[Scale]:
        """Retrieves scales from the Core. With no arguments, retrieves every scale.

        Each filter field takes a value, a list of values, or an operator, and a scale
        must match every field. A plain ``key``, ``handle``, or ``name`` returns one
        scale.

        :param key: Keeps scales with this key.
        :param handle: Keeps scales with this handle.
        :param name: Keeps scales with this name.
        :param projects: Keeps the scales of any of these projects.
        :param and_: Keeps scales that match every filter in the list.
        :param or_: Keeps scales that match any filter in the list.
        :param not_: Keeps scales that do not match the filter.
        :param where: A filter tree that the scales must also match.
        :param keys: Keeps scales with one of these keys.
        :param names: Keeps scales with one of these names.
        :param search_term: A fuzzy search term matched against the names and the serial
            numbers.
        :param limit: The maximum number of scales to retrieve.
        :param order: The order of the scales. Defaults to no set order.
        :param after: Retrieves the scales past this position in the order: the key of
            the last scale of the page before, and its value of the order field.
        :param include_uses: Whether to fill each scale's uses with the resource IDs of
            the resources that use it and that the caller can read. Scales come back
            with no uses when false.
        :param one: Returns one scale for any filter.
        :returns: One scale for a plain ``key``, ``handle``, or ``name`` or when ``one``
            is set, otherwise a list of them. The list leaves out keys that do not
            exist.
        :raises NotFoundError: If one scale is wanted and none matches.
        :raises MultipleFoundError: If one scale is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one scale is wanted
            beside a limit or a cursor.
        """
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(
            key=None if keys is None else filter.Set[Key](in_=keys),
            name=None if names is None else filter.String(in_=names),
        )
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
            include_uses=include_uses,
        )
        res = self._client.send("/scale/retrieve", req, RetrieveResponse)
        return sole("scale", req, res.scales) if single else res.scales

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a scale, in order, in one transaction.

        :param key: The key of the scale.
        :param actions: The actions to apply, such as a ``set`` of ``serial_number``.
        :raises NotFoundError: If no scale has the given key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/scale/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes one or more scales. Deleting a scale that does not exist is not an
        error.

        :param keys: A single key or a list of keys to delete.
        :raises ValidationError: If a record uses a scale. The Core then deletes none.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/scale/delete", req, Empty)
