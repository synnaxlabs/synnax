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
from synnax import project as project_, user as user_
from synnax.panel import actions_gen
from synnax.panel.types_gen import (
    Cursor,
    Key,
    Order,
    Panel,
    RetrieveRequest,
    RetrieveResponse,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    panels: list[Panel]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    panels: list[Panel]


class Client:
    """Client for creating, retrieving, editing, and deleting panels on a Synnax
    Core. A panel is a tree of visualization tabs. A shared panel with no project is
    global.
    """

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self,
        *,
        name: str,
        project: project_.Key | None = None,
        rename_if_taken: bool = ...,
    ) -> Panel: ...

    @overload
    def create(
        self,
        panels: Panel,
        *,
        rename_if_taken: bool = ...,
    ) -> Panel: ...

    @overload
    def create(
        self,
        panels: list[Panel],
        *,
        rename_if_taken: bool = ...,
    ) -> list[Panel]: ...

    def create(
        self,
        panels: Panel | list[Panel] | None = None,
        *,
        name: str = "",
        project: project_.Key | None = None,
        rename_if_taken: bool = False,
    ) -> Panel | list[Panel]:
        """Create one or more panels.

        :param panels: A single panel or a list of them. A shared panel with no project
            is global. When omitted, a panel is created from the ``name`` and
            ``project`` keyword arguments.
        :param name: The name of the panel to create when ``panels`` is omitted.
        :param project: The key of the project that holds the panel when ``panels`` is
            omitted.
        :param rename_if_taken: Whether a panel whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created panel, or a list of created panels when ``panels`` is a
            list.
        :raises ValidationError: If a draft does not belong to a project, or the name of
            a panel is taken.
        """
        is_single = not isinstance(panels, list)
        if panels is None:
            panels = [Panel(name=name, project=project)]
        req = _CreateRequest(panels=normalize(panels), rename_if_taken=rename_if_taken)
        res = self._client.send("/panel/create", req, _CreateResponse)
        return res.panels[0] if is_single else res.panels

    def delete(self, keys: Key | list[Key]) -> None:
        """Delete one or more panels by key.

        :param keys: A single panel key or a list of keys to delete.
        """
        self._client.send(
            "/panel/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def rename(self, key: Key, name: str) -> None:
        """Rename a panel.

        :param key: The key of the panel to rename.
        :param name: The new name for the panel.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a panel, in order, in one transaction.

        :param key: The key of the panel.
        :param actions: The actions to apply, such as ``panel.insert_tabs`` and
            ``panel.split_tab``.
        :raises NotFoundError: If no panel has the given key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/panel/dispatch", req, Empty)

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        owners: user_.Key | list[user_.Key] = ...,
        owned: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        one: bool = ...,
    ) -> Panel: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        projects: project_.Key | list[project_.Key] = ...,
        owners: user_.Key | list[user_.Key] = ...,
        owned: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        one: bool = ...,
    ) -> Panel: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        owners: user_.Key | list[user_.Key] = ...,
        owned: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        one: Literal[True],
    ) -> Panel: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        projects: project_.Key | list[project_.Key] = ...,
        owners: user_.Key | list[user_.Key] = ...,
        owned: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        order: Order | None = ...,
        after: Cursor | None = ...,
        one: Literal[False] = ...,
    ) -> list[Panel]: ...

    def retrieve(
        self,
        *,
        keys: list[Key] | None = None,
        where: Where | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Panel | list[Panel]:
        """Retrieves panels. With no arguments, retrieves every panel.

        Each filter field takes a value, a list of values, or an operator, and a panel
        must match every field. A plain ``key`` or ``handle`` returns one panel.

        :param key: Keeps panels with this key.
        :param handle: Keeps panels with this handle.
        :param and_: Keeps panels that match every filter in the list.
        :param or_: Keeps panels that match any filter in the list.
        :param not_: Keeps panels that do not match the filter.
        :param where: A filter tree that the panels must also match.
        :param keys: Keeps panels with one of these keys.
        :param projects: Keeps the panels owned by any of these projects.
        :param owners: Keeps the drafts of any of these users.
        :param owned: Keeps only drafts when True, and only shared panels when False.
        :param search_term: A fuzzy search term matched against panel names.
        :param limit: The maximum number of panels to retrieve.
        :param order: The order of the panels. Defaults to no set order.
        :param after: Retrieves the panels past this position in the order: the key of
            the last panel of the page before, and its value of the order field.
        :param one: Returns one panel for any filter.
        :returns: One panel for a plain ``key`` or ``handle`` or when ``one`` is set,
            otherwise a list of panels. The list leaves out keys that do not exist.
        :raises NotFoundError: If one panel is wanted and none matches.
        :raises MultipleFoundError: If one panel is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one panel is wanted
            beside a limit or a cursor.
        """
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
        )
        res = self._client.send("/panel/retrieve", req, RetrieveResponse)
        return sole("panel", req, res.panels) if single else res.panels
