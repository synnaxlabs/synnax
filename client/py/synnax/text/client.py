#  Copyright 2026 Synnax Labs, Inc.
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
from synnax import color as color_, project as project_
from synnax.exceptions import ValidationError
from synnax.text import actions_gen
from synnax.text.types_gen import (
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Style,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    text_styles: list[Style]
    rename_if_taken: bool = False


_CreateResponse = _CreateRequest


class _RetrieveBuiltinsResponse(BaseModel):
    text_styles: list[Style] = []


class Client:
    """Client for creating, retrieving, changing, and deleting text styles in a
    Core."""

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self,
        *,
        name: str,
        size: int,
        weight: int,
        color: color_.Ref | color_.Crude | None = ...,
        project: project_.Key | None = ...,
        rename_if_taken: bool = ...,
    ) -> Style: ...

    @overload
    def create(
        self,
        text_styles: Style,
        *,
        rename_if_taken: bool = ...,
    ) -> Style: ...

    @overload
    def create(
        self,
        text_styles: list[Style],
        *,
        rename_if_taken: bool = ...,
    ) -> list[Style]: ...

    def create(
        self,
        text_styles: Style | list[Style] | None = None,
        *,
        name: str | None = None,
        size: int | None = None,
        weight: int | None = None,
        color: color_.Ref | color_.Crude | None = None,
        project: project_.Key | None = None,
        rename_if_taken: bool = False,
    ) -> Style | list[Style]:
        """Creates one or more text styles.

        :param text_styles: A single text style or a list of them. When omitted, a text
            style is created from the keyword arguments.
        :param name: The name of the text style. Each parameter from here to
            ``project`` applies only when ``text_styles`` is omitted.
        :param size: The font size in pixels, from 8 to 120.
        :param weight: The font weight, as in CSS: 400 is normal and 600 is bold.
        :param color: The color of the text: a named color or a fixed color. When None,
            the theme picks the color.
        :param project: The key of the project that holds the text style. When None, the
            text style is global.
        :param rename_if_taken: Whether a text style whose name is taken gets the first
            free number, such as ``"Heading (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created text style, or a list of them when ``text_styles`` is a
            list.
        :raises ValidationError: If ``text_styles`` is omitted with no ``name``,
            ``size``, or ``weight``, or if a text style with a given key already exists.
        """
        is_single = not isinstance(text_styles, list)
        if text_styles is None:
            if name is None or size is None or weight is None:
                raise ValidationError(
                    "A text style needs a name, a size, and a weight."
                )
            text_styles = Style(
                name=name,
                size=size,
                weight=weight,
                color=None if color is None else color_.to_ref(color),
                project=project,
            )
        req = _CreateRequest(
            text_styles=normalize(text_styles), rename_if_taken=rename_if_taken
        )
        res = self._client.send("/text/style/create", req, _CreateResponse)
        return res.text_styles[0] if is_single else res.text_styles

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
        one: bool = ...,
    ) -> Style: ...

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
        one: bool = ...,
    ) -> Style: ...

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
        one: bool = ...,
    ) -> Style: ...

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
        one: Literal[True],
    ) -> Style: ...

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
        one: Literal[False] = ...,
    ) -> list[Style]: ...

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
        one: bool = False,
        **fields: Any,
    ) -> Style | list[Style]:
        """Retrieves text styles from the Core. With no arguments, retrieves every
        text style.

        Each filter field takes a value, a list of values, or an operator, and a text
        style must match every field. A plain ``key``, ``handle``, or ``name`` returns
        one text style.

        :param key: Keeps text styles with this key.
        :param handle: Keeps text styles with this handle.
        :param name: Keeps text styles with this name.
        :param projects: Keeps the text styles of any of these projects.
        :param and_: Keeps text styles that match every filter in the list.
        :param or_: Keeps text styles that match any filter in the list.
        :param not_: Keeps text styles that do not match the filter.
        :param where: A filter tree that the text styles must also match.
        :param keys: Keeps text styles with one of these keys.
        :param names: Keeps text styles with one of these names.
        :param search_term: A fuzzy search term matched against the names.
        :param limit: The maximum number of text styles to retrieve.
        :param order: The order of the text styles. Defaults to no set order.
        :param after: Retrieves the text styles past this position in the order: the
            key of the last text style of the page before, and its value of the order
            field.
        :param one: Returns one text style for any filter.
        :returns: One text style for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of them. The list leaves out keys that do
            not exist.
        :raises NotFoundError: If one text style is wanted and none matches.
        :raises MultipleFoundError: If one text style is wanted and more than one
            matches.
        :raises ValidationError: If a filter field is None, or if one text style is
            wanted beside a limit or a cursor.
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
        )
        res = self._client.send("/text/style/retrieve", req, RetrieveResponse)
        return sole("text style", req, res.text_styles) if single else res.text_styles

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a text style, in order, in one transaction.

        :param key: The key of the text style.
        :param actions: The actions to apply, such as a ``set`` of ``name``,
            ``size``, or ``weight``.
        :raises NotFoundError: If no text style has the given key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/text/style/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes one or more text styles. Deleting a text style that does not
        exist is not an error.

        :param keys: A single key or a list of keys to delete.
        :raises ValidationError: If one is built in. The Core then deletes none.
        """
        self._client.send(
            "/text/style/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def retrieve_builtins(self) -> list[Style]:
        """Retrieves the text styles that the Core ships, with their shipped values. A
        stored built-in can differ from its shipped values, because users can edit it.
        """
        return self._client.send(
            "/text/style/retrieve-builtins", Empty(), _RetrieveBuiltinsResponse
        ).text_styles
