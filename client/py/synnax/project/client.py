#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
import zipfile
from typing import Any, Literal, overload

from pydantic import BaseModel

from alamos import NOOP, Instrumentation
from freighter import Empty, HTTPClient, RequestTooLarge, UnaryClient
from synnax import imex
from synnax.exceptions import TooLargeError, _too_large
from synnax.project import actions_gen
from synnax.project.types_gen import (
    Cursor,
    Key,
    Order,
    Project,
    RetrieveRequest,
    RetrieveResponse,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.fs import FilePath, stream_to_file
from x.lists import normalize


class _CreateRequest(BaseModel):
    projects: list[Project]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    projects: list[Project]


class _ExportRequest(BaseModel):
    key: Key
    encoding: imex.Encoding


class _ImportResponse(BaseModel):
    project: Project


class Client:
    """Client for creating, retrieving, editing, deleting, exporting, and importing
    projects on a Synnax cluster.

    A project is a named, persistable container that groups the panels of the Console
    application.
    """

    _client: UnaryClient
    _files: HTTPClient
    instrumentation: Instrumentation = NOOP

    def __init__(
        self,
        *,
        client: UnaryClient,
        files: HTTPClient,
        instrumentation: Instrumentation = NOOP,
    ) -> None:
        """
        :param client: Sends each request that moves no files.
        :param files: Moves the files of a project. The Core can need long for a large
            project, so it must have no read timeout.
        :param instrumentation: Traces the calls.
        """
        self._client = client
        self._files = files
        self.instrumentation = instrumentation

    @overload
    def create(
        self,
        *,
        name: str,
        rename_if_taken: bool = ...,
    ) -> Project: ...

    @overload
    def create(
        self,
        projects: Project,
        *,
        rename_if_taken: bool = ...,
    ) -> Project: ...

    @overload
    def create(
        self,
        projects: list[Project],
        *,
        rename_if_taken: bool = ...,
    ) -> list[Project]: ...

    def create(
        self,
        projects: Project | list[Project] | None = None,
        *,
        name: str = "",
        rename_if_taken: bool = False,
    ) -> Project | list[Project]:
        """Create one or more projects.

        :param projects: A single project or a list of them. When omitted, a
            project is created from the ``name`` keyword argument.
        :param name: The name of the project to create when ``projects`` is omitted.
        :param rename_if_taken: Whether a project whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created project, or a list of created projects when ``projects``
            is a list. Each project passed in names the created one from then on.
        """
        is_single = not isinstance(projects, list)
        records = normalize(Project(name=name) if projects is None else projects)
        req = _CreateRequest(projects=records, rename_if_taken=rename_if_taken)
        res = self._client.send("/project/create", req, _CreateResponse)
        # The Core keeps the key that each project made for itself.
        for p in records:
            p.model_fields_set.add("key")
        return res.projects[0] if is_single else res.projects

    def delete(self, keys: Key | list[Key]) -> None:
        """Delete one or more projects by key.

        :param keys: A single project key or a list of keys to delete.
        """
        self._client.send(
            "/project/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def rename(self, key: Key, name: str) -> None:
        """Rename a project.

        :param key: The key of the project to rename.
        :param name: The new name for the project.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a project, in order, in one transaction.

        :param key: The key of the project.
        :param actions: The actions to apply, such as ``project.set``.
        :raises NotFoundError: If no project has the given key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/project/dispatch", req, Empty)

    def export(
        self, key: Key, dest: FilePath, *, encoding: imex.Encoding = "JSON"
    ) -> list[imex.UnnamedLink]:
        """Exports a project to dest as a zip archive.

        The archive has one file per record, in a folder per type. It also holds each
        global item that the project uses. Two exports of a project that did not change
        give the same bytes.

        :param key: The key of the project to export.
        :param dest: The path to write the archive to. ``import_`` takes it only with a
            ``.zip`` extension. The write is atomic: a failure leaves an existing dest
            as it was.
        :param encoding: The serialization of the files.
        :returns: The links that the files leave out, since no path names the record of
            each, such as a tab with a range. An import gets none of them.
        :raises NotFoundError: If no project exists for key.
        """
        res = self._files.send(
            "/project/export",
            _ExportRequest(key=key, encoding=encoding),
            imex.ExportedFiles,
        )
        body = io.BytesIO()
        with zipfile.ZipFile(body, "w") as archive:
            for path, text in sorted(res.files.items()):
                # An entry made from a path alone holds the time of the call, and only
                # its owner can read the file that it unpacks to.
                entry = zipfile.ZipInfo(path)
                entry.external_attr = 0o644 << 16
                archive.writestr(entry, text, zipfile.ZIP_DEFLATED)
        stream_to_file([body.getvalue()], dest)
        return res.unnamed

    def import_(self, source: FilePath, *, rename_if_taken: bool = False) -> Project:
        """Imports a zip archive that ``export`` or an older Console wrote, streamed
        from disk.

        The Core creates a new project and imports every file in one transaction, so a
        failure leaves nothing behind. The project uses each global item that the Core
        already has, and gets its own copy of the others. It makes no device:
        ``client.tree.apply_copy`` does. A status lists each device left out, and each
        link that the Core has no match for.

        An archive from v0.62 or older names each channel by key, and a newer one does
        so for a channel that its exporter could not see. The Core keeps a key only when
        it had that channel in v0.62, leaves out each other link, and stores a status
        that lists them all.

        :param source: The path of the archive. It must have a ``.zip`` extension.
        :param rename_if_taken: Whether a project whose name is taken gets the first
            free number, such as ``"Stand 4 (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created project.
        :raises TooLargeError: If the client, the Core or a proxy refuses the file
            because of its size.
        :raises ValidationError: If the archive is no export of a project, if a file
            cannot be imported, or if a file names a channel that the Core does not
            have.
        """
        try:
            return self._files.upload(
                "/project/import",
                source,
                _ImportResponse,
                params={"rename_if_taken": rename_if_taken},
            ).project
        except RequestTooLarge as e:
            raise TooLargeError(_too_large("file", e)) from e

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        one: bool = ...,
    ) -> Project: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: str,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        one: bool = ...,
    ) -> Project: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        name: filter.StringInput = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        one: bool = ...,
    ) -> Project: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        one: Literal[True],
    ) -> Project: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        name: list[str] | filter.StringDict | filter.String = ...,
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
    ) -> list[Project]: ...

    def retrieve(
        self,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Project | list[Project]:
        """Retrieves projects. With no arguments, retrieves every project.

        Each filter field takes a value, a list of values, or an operator, and a project
        must match every field. A plain ``key``, ``handle``, or ``name`` returns one
        project.

        :param key: Keeps projects with this key.
        :param handle: Keeps projects with this handle.
        :param name: Keeps projects with this name.
        :param and_: Keeps projects that match every filter in the list.
        :param or_: Keeps projects that match any filter in the list.
        :param not_: Keeps projects that do not match the filter.
        :param where: A filter tree that the projects must also match.
        :param keys: Keeps projects with one of these keys.
        :param search_term: A fuzzy search term matched against project names.
        :param limit: The maximum number of projects to retrieve.
        :param order: The order of the projects. Defaults to no set order.
        :param after: Retrieves the projects past this position in the order: the key of
            the last project of the page before, and its value of the order field.
        :param one: Returns one project for any filter.
        :returns: One project for a plain ``key``, ``handle``, or ``name``, or when
            ``one`` is set, otherwise a list of projects. The list leaves out keys that
            do not exist.
        :raises NotFoundError: If one project is wanted and none matches.
        :raises MultipleFoundError: If one project is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one project is wanted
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
        res = self._client.send("/project/retrieve", req, RetrieveResponse)
        return sole("project", req, res.projects) if single else res.projects
