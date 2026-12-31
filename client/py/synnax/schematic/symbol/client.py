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

from freighter import Empty, FileTransport, RequestTooLarge, UnaryClient
from synnax import group, imex, project
from synnax.exceptions import TooLargeError, _too_large
from synnax.group import member as group_member
from synnax.schematic.symbol import actions_gen
from synnax.schematic.symbol.types_gen import (
    Builtin,
    Key,
    RetrieveRequest,
    RetrieveResponse,
    Symbol,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.fs import FilePath
from x.lists import normalize


class _CreateRequest(BaseModel):
    symbols: list[Symbol]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    symbols: list[Symbol]


class _DeleteGroupRequest(BaseModel):
    key: group.Key


class _ExportGroupRequest(BaseModel):
    key: group.Key
    encoding: imex.Encoding


class _ImportGroupResponse(BaseModel):
    group: group.Group


class _RetrieveBuiltinsResponse(BaseModel):
    builtins: list[Builtin] = []


class Client:
    """Client for creating, retrieving, renaming, deleting, exporting, and importing
    schematic symbols.

    A symbol is a reusable visual component that schematics place on their diagrams.
    """

    _client: UnaryClient
    _file_transport: FileTransport

    def __init__(self, client: UnaryClient, file_transport: FileTransport) -> None:
        self._client = client
        self._file_transport = file_transport

    @overload
    def create(
        self,
        symbols: Symbol,
        *,
        rename_if_taken: bool = ...,
    ) -> Symbol: ...

    @overload
    def create(
        self,
        symbols: list[Symbol],
        *,
        rename_if_taken: bool = ...,
    ) -> list[Symbol]: ...

    def create(
        self,
        symbols: Symbol | list[Symbol],
        *,
        rename_if_taken: bool = False,
    ) -> Symbol | list[Symbol]:
        """Creates one or more symbols. A symbol's ``group`` places it, in the project
        of that group. A symbol with no group sits in none.

        :param symbols: A single symbol or a list of them.
        :param rename_if_taken: Whether a symbol whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created symbol, or a list of created symbols when ``symbols`` is
            a list.
        """
        is_single = not isinstance(symbols, list)
        res = self._client.send(
            "/schematic/symbol/create",
            _CreateRequest(symbols=normalize(symbols), rename_if_taken=rename_if_taken),
            _CreateResponse,
        )
        return res.symbols[0] if is_single else res.symbols

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        groups: group.Key | list[group.Key] = ...,
        grouped: bool = ...,
        projects: project.Key | list[project.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: bool = ...,
    ) -> Symbol: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        groups: group.Key | list[group.Key] = ...,
        grouped: bool = ...,
        projects: project.Key | list[project.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: bool = ...,
    ) -> Symbol: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        groups: group.Key | list[group.Key] = ...,
        grouped: bool = ...,
        projects: project.Key | list[project.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: Literal[True],
    ) -> Symbol: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        groups: group.Key | list[group.Key] = ...,
        grouped: bool = ...,
        projects: project.Key | list[project.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: Literal[False] = ...,
    ) -> list[Symbol]: ...

    def retrieve(
        self,
        *,
        keys: list[Key] | None = None,
        where: Where | None = None,
        search_term: str = "",
        include_uses: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Symbol | list[Symbol]:
        """Retrieves symbols. With no arguments, retrieves every symbol.

        Each filter field takes a value, a list of values, or an operator, and a symbol
        must match every field. A plain ``key`` or ``handle`` returns one symbol.

        :param key: Keeps symbols with this key.
        :param handle: Keeps symbols with this handle.
        :param groups: Keeps symbols in any of these groups.
        :param grouped: Keeps only symbols in a group when True, and only symbols in no
            group when False.
        :param projects: Keeps the symbols of any of these projects.
        :param and_: Keeps symbols that match every filter in the list.
        :param or_: Keeps symbols that match any filter in the list.
        :param not_: Keeps symbols that do not match the filter.
        :param where: A filter tree that the symbols must also match.
        :param keys: Keeps symbols with one of these keys.
        :param search_term: A fuzzy search term matched against symbol names.
        :param include_uses: Whether to fill each symbol's uses with the resource IDs of
            the schematics that use it and that the caller can read. Symbols come back
            with no uses when false.
        :param one: Returns one symbol for any filter.
        :returns: One symbol for a plain ``key`` or ``handle`` or when ``one`` is set,
            otherwise a list of symbols. The list leaves out keys that do not exist.
        :raises NotFoundError: If one symbol is wanted and none matches.
        :raises MultipleFoundError: If one symbol is wanted and more than one matches.
        :raises ValidationError: If a filter field is None.
        """
        single = returns_one(fields, one)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            include_uses=include_uses,
        )
        res = self._client.send("/schematic/symbol/retrieve", req, RetrieveResponse)
        return sole("symbol", req, res.symbols) if single else res.symbols

    def rename(self, key: Key, name: str) -> None:
        """Renames a symbol.

        :param key: The key of the symbol to rename.
        :param name: The new name for the symbol.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a symbol, in order, in one transaction.

        :param key: The key of the symbol.
        :param actions: The actions to apply, such as ``schematic.symbol.set``.
        :raises NotFoundError: If no symbol has the key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/schematic/symbol/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes one or more symbols by key.

        :param keys: A single symbol key or a list of keys to delete.
        """
        self._client.send(
            "/schematic/symbol/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def set_group(self, keys: Key | list[Key], group: group.Key | None = None) -> None:
        """Moves symbols into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the symbols into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/schematic/symbol/dispatch", keys, group)

    def delete_group(self, key: group.Key) -> None:
        """Deletes a group and every symbol in it in one transaction.

        :param key: The key of the group to delete.
        """
        self._client.send(
            "/schematic/symbol/group/delete", _DeleteGroupRequest(key=key), Empty
        )

    def export_group(
        self, key: group.Key, dest: FilePath, *, encoding: imex.Encoding = "JSON"
    ) -> None:
        """Exports every symbol in a group as a bundle, streaming it into dest.

        The bundle is a zip archive with one file per symbol and a manifest.json that
        names the group. When two symbols take the same filename, a numeric suffix
        keeps them apart. Children that are not symbols are left out.

        :param key: The key of the group to export.
        :param dest: The path to write the bundle to. It must have a ``.zip``
            extension. The write is atomic: a failure leaves an existing dest as it was.
        :param encoding: The serialization of the member files.
        :raises NotFoundError: If no group exists for key.
        """
        self._file_transport.download(
            "/schematic/symbol/group/export",
            _ExportGroupRequest(key=key, encoding=encoding),
            dest=dest,
        )

    def import_group(self, source: FilePath) -> group.Group:
        """Imports a symbol group bundle from a zip archive, streamed from disk.

        The Core creates a new top-level symbol group and imports every symbol in one
        transaction, so a failure leaves nothing behind.

        :param source: The path of the bundle. It must have a ``.zip`` extension.
        :returns: The created group.
        :raises TooLargeError: If the client, the Core or a proxy refuses the file
            because of its size.
        :raises ValidationError: If the manifest is missing, malformed, or of another
            bundle kind, if two member names collide, or if a member is not a symbol.
        """
        try:
            return self._file_transport.upload(
                "/schematic/symbol/group/import", source, _ImportGroupResponse
            ).group
        except RequestTooLarge as e:
            raise TooLargeError(_too_large("file", e)) from e

    def retrieve_builtins(self) -> list[Builtin]:
        """Retrieves the symbols that the Core ships, with their states and commands.
        Pluto holds their drawings.
        """
        return self._client.send(
            "/schematic/symbol/retrieve-builtins", Empty(), _RetrieveBuiltinsResponse
        ).builtins
