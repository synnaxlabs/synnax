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

from freighter import Empty, FileTransport, UnaryClient
from synnax import group as group_, project as project_
from synnax.group import member as group_member
from synnax.schematic import actions_gen, symbol
from synnax.schematic.types_gen import (
    Key,
    RetrieveRequest,
    RetrieveResponse,
    Schematic,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    schematics: list[Schematic]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    schematics: list[Schematic]


class Client:
    """Client for creating, retrieving, editing, copying, and deleting schematics.

    A schematic is a diagram of symbols and the connections between them. Every
    schematic belongs to a project.
    """

    symbols: symbol.Client
    _client: UnaryClient

    def __init__(self, client: UnaryClient, file_transport: FileTransport) -> None:
        self._client = client
        self.symbols = symbol.Client(client, file_transport)

    @overload
    def create(
        self,
        *,
        name: str,
        project: project_.Key,
        rename_if_taken: bool = ...,
    ) -> Schematic: ...

    @overload
    def create(
        self,
        schematics: Schematic,
        *,
        rename_if_taken: bool = ...,
    ) -> Schematic: ...

    @overload
    def create(
        self,
        schematics: list[Schematic],
        *,
        rename_if_taken: bool = ...,
    ) -> list[Schematic]: ...

    def create(
        self,
        schematics: Schematic | list[Schematic] | None = None,
        *,
        name: str = "",
        project: project_.Key | None = None,
        rename_if_taken: bool = False,
    ) -> Schematic | list[Schematic]:
        """Create one or more schematics.

        :param schematics: A single schematic or a list of them. Each one belongs to a
            project. When omitted, a schematic is created from the ``name`` and
            ``project`` keyword arguments.
        :param name: The name of the schematic to create when ``schematics`` is omitted.
        :param project: The key of the project that holds the schematic when
            ``schematics`` is omitted.
        :param rename_if_taken: Whether a schematic whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created schematic, or a list of created schematics when
            ``schematics`` is a list.
        :raises ValidationError: If a schematic does not belong to a project.
        """
        is_single = not isinstance(schematics, list)
        if schematics is None:
            schematics = Schematic(name=name, project=project)
        req = _CreateRequest(
            schematics=normalize(schematics), rename_if_taken=rename_if_taken
        )
        res = self._client.send("/schematic/create", req, _CreateResponse)
        return res.schematics[0] if is_single else res.schematics

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        one: bool = ...,
    ) -> Schematic: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        projects: project_.Key | list[project_.Key] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        one: bool = ...,
    ) -> Schematic: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        one: Literal[True],
    ) -> Schematic: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        projects: project_.Key | list[project_.Key] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        one: Literal[False] = ...,
    ) -> list[Schematic]: ...

    def retrieve(
        self,
        *,
        keys: list[Key] | None = None,
        where: Where | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Schematic | list[Schematic]:
        """Retrieves schematics. With no arguments, retrieves every schematic.

        Each filter field takes a value, a list of values, or an operator, and a
        schematic must match every field. A plain ``key`` or ``handle`` returns one
        schematic.

        :param key: Keeps schematics with this key.
        :param handle: Keeps schematics with this handle.
        :param and_: Keeps schematics that match every filter in the list.
        :param or_: Keeps schematics that match any filter in the list.
        :param not_: Keeps schematics that do not match the filter.
        :param where: A filter tree that the schematics must also match.
        :param keys: Keeps schematics with one of these keys.
        :param projects: Keeps the schematics owned by any of these projects.
        :param groups: Keeps schematics in any of these groups.
        :param grouped: Keeps only schematics in a group when True, and only schematics
            in no group when False.
        :param one: Returns one schematic for any filter.
        :returns: One schematic for a plain ``key`` or ``handle`` or when ``one`` is
            set, otherwise a list of schematics. The list leaves out keys that do not
            exist.
        :raises NotFoundError: If one schematic is wanted and none matches.
        :raises MultipleFoundError: If one schematic is wanted and more than one
            matches.
        :raises ValidationError: If a filter field is None.
        """
        single = returns_one(fields, one)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields)
        )
        res = self._client.send("/schematic/retrieve", req, RetrieveResponse)
        return sole("schematic", req, res.schematics) if single else res.schematics

    def rename(self, key: Key, name: str) -> None:
        """Renames a schematic.

        :param key: The key of the schematic to rename.
        :param name: The new name for the schematic.
        :raises NotFoundError: If no schematic exists for key.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a schematic, in order, in one transaction.

        :param key: The key of the schematic.
        :param actions: The actions to apply, such as ``schematic.set_node`` and
            ``schematic.add_edge``.
        :raises NotFoundError: If no schematic has the given key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/schematic/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes one or more schematics by key.

        :param keys: A single schematic key or a list of keys to delete.
        """
        self._client.send(
            "/schematic/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves schematics into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the schematics into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/schematic/dispatch", keys, group)
