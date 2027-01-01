#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import base64
from typing import Any, Literal, overload
from uuid import uuid4

from pydantic import BaseModel, field_serializer

from alamos import NOOP, Instrumentation
from freighter import Empty, UnaryClient
from synnax import project as project_
from synnax.exceptions import PathError, UnexpectedError
from synnax.icd import actions_gen
from synnax.icd.types_gen import (
    ICD,
    Cursor,
    ImportFormat,
    Key,
    Message,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.exceptions import ExceptionPayload, Registry
from x.lists import normalize


class _CreateRequest(BaseModel):
    icds: list[ICD]
    rename_if_taken: bool = False


_CreateResponse = _CreateRequest


class _CheckRequest(BaseModel):
    icd: ICD


class _CheckResponse(BaseModel):
    problems: list[ExceptionPayload]


class _ImportRequest(BaseModel):
    key: Key
    name: str = ""
    format: ImportFormat
    data: bytes
    rename_if_taken: bool = False

    # Pydantic's base64 is the URL-safe alphabet, which the Core does not decode.
    @field_serializer("data")
    def _serialize_data(self, data: bytes) -> str:
        return base64.b64encode(data).decode()


class _ImportResponse(BaseModel):
    icd: ICD


class Client:
    """Client for creating, checking, retrieving, and deleting ICDs on a Synnax cluster.

    An ICD (interface control document) holds the messages a device sends and receives
    on a bus or byte stream. Tasks reference an ICD by key.
    """

    _client: UnaryClient
    instrumentation: Instrumentation = NOOP

    def __init__(
        self,
        client: UnaryClient,
        registry: Registry,
        instrumentation: Instrumentation = NOOP,
    ) -> None:
        """
        :param client: Sends the requests of the client to the Core.
        :param registry: Decodes the problems that a check returns.
        """
        self._client = client
        self._registry = registry
        self.instrumentation = instrumentation

    @overload
    def create(
        self,
        *,
        name: str,
        messages: list[Message] | None = None,
        project: project_.Key | None = None,
        rename_if_taken: bool = ...,
    ) -> ICD: ...

    @overload
    def create(
        self,
        icds: ICD,
        *,
        rename_if_taken: bool = ...,
    ) -> ICD: ...

    @overload
    def create(
        self,
        icds: list[ICD],
        *,
        rename_if_taken: bool = ...,
    ) -> list[ICD]: ...

    def create(
        self,
        icds: ICD | list[ICD] | None = None,
        *,
        name: str = "",
        messages: list[Message] | None = None,
        project: project_.Key | None = None,
        rename_if_taken: bool = False,
    ) -> ICD | list[ICD]:
        """Create one or more ICDs.

        :param icds: A single ICD or a list of them. When omitted, an ICD is created
            from the ``name``, ``messages``, and ``project`` keyword arguments.
        :param name: The name of the ICD to create when ``icds`` is omitted.
        :param messages: The messages of the ICD to create when ``icds`` is omitted.
        :param project: The key of the project that holds the ICD when ``icds`` is
            omitted. When None, the ICD is global.
        :param rename_if_taken: Whether an ICD whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created ICD, or a list of created ICDs when ``icds`` is a list.
        :raises ValidationError: If an ICD with the same key exists, or if an ICD or one
            of its messages breaks a rule of its schema. Problems that ``check`` finds
            do not stop a save.
        """
        is_single = not isinstance(icds, list)
        if icds is None:
            icds = [
                ICD(
                    name=name,
                    messages=messages if messages is not None else [],
                    project=project,
                )
            ]
        req = _CreateRequest(icds=normalize(icds), rename_if_taken=rename_if_taken)
        res = self._client.send("/icd/create", req, _CreateResponse)
        return res.icds[0] if is_single else res.icds

    def check(self, icd: ICD) -> list[PathError]:
        """Check an ICD without saving it.

        :param icd: The ICD to check.
        :returns: Every problem in the ICD as an error at the path of the bad value, or
            an empty list. Each error holds a ValidationError.
        """
        res = self._client.send("/icd/check", _CheckRequest(icd=icd), _CheckResponse)
        return [self._path_error(p) for p in res.problems]

    def _path_error(self, pld: ExceptionPayload) -> PathError:
        err = self._registry.decode(pld)
        if not isinstance(err, PathError):
            raise UnexpectedError(f"a check returned a problem without a path: {err}")
        return err

    def delete(self, keys: Key | list[Key]) -> None:
        """Delete one or more ICDs by key.

        :param keys: A single ICD key or a list of keys to delete.
        """
        self._client.send(
            "/icd/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def rename(self, key: Key, name: str) -> None:
        """Rename an ICD.

        :param key: The key of the ICD to rename.
        :param name: The new name for the ICD.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to an ICD, in order, in one transaction.

        :param key: The key of the ICD.
        :param actions: The actions to apply, such as ``icd.set`` and ``icd.insert``.
        :raises NotFoundError: If no ICD has the key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/icd/dispatch", req, Empty)

    def import_file(
        self,
        data: bytes,
        format: ImportFormat,
        *,
        key: Key | None = None,
        name: str | None = None,
        rename_if_taken: bool = False,
    ) -> ICD:
        """Import an interface control document file into an ICD. Give exactly one of
        key and name.

        :param data: The contents of the file.
        :param format: The format of the file: "dbc", "csv", "xlsx", or "xtce".
        :param key: The key of an existing ICD, whose messages the import replaces.
            Messages and fields that match existing ones by name keep their keys.
        :param name: The name of a new ICD that the import creates to hold the
            messages. A file that fails to import creates no ICD.
        :param rename_if_taken: Whether a new ICD whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The ICD after the import.
        :raises ValueError: If neither or both of key and name are given, or the name
            is empty.
        :raises ValidationError: If the file cannot be parsed or the result is invalid.
        """
        if (key is None) == (name is None):
            raise ValueError("import_file takes exactly one of key and name")
        if name == "":
            raise ValueError("import_file takes a name that is not empty")
        req = _ImportRequest(
            key=uuid4() if key is None else key,
            name=name or "",
            format=format,
            data=data,
            rename_if_taken=rename_if_taken,
        )
        return self._client.send("/icd/import", req, _ImportResponse).icd

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: bool = ...,
    ) -> ICD: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: bool = ...,
    ) -> ICD: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        one: Literal[True],
    ) -> ICD: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        order: Order | None = ...,
        limit: int | None = ...,
        after: Cursor | None = ...,
        include_uses: bool = ...,
        one: Literal[False] = ...,
    ) -> list[ICD]: ...

    def retrieve(
        self,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        search_term: str = "",
        order: Order | None = None,
        limit: int | None = None,
        after: Cursor | None = None,
        include_uses: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> ICD | list[ICD]:
        """Retrieves ICDs. With no arguments, retrieves every ICD.

        Each filter field takes a value, a list of values, or an operator, and an ICD
        must match every field. A plain ``key`` or ``handle`` returns one ICD.

        :param key: Keeps ICDs with this key.
        :param handle: Keeps ICDs with this handle.
        :param projects: Keeps the ICDs of any of these projects.
        :param and_: Keeps ICDs that match every filter in the list.
        :param or_: Keeps ICDs that match any filter in the list.
        :param not_: Keeps ICDs that do not match the filter.
        :param where: A filter tree that the ICDs must also match.
        :param keys: Keeps ICDs with one of these keys.
        :param search_term: A fuzzy search term matched against ICD names and the names
            of their messages. A match in an ICD name ranks above the same match in a
            message name.
        :param order: Sorts the ICDs. With no order, they come in no set order.
        :param limit: The maximum number of ICDs to retrieve.
        :param after: Retrieves the ICDs strictly past this position in their order.
        :param include_uses: Whether to fill each ICD's uses with the resource IDs of
            the tasks that use it and that the caller can read. ICDs come back with no
            uses when false.
        :param one: Returns one ICD for any filter.
        :returns: One ICD for a plain ``key`` or ``handle`` or when ``one`` is set,
            otherwise a list of ICDs. The list leaves out keys that do not exist.
        :raises NotFoundError: If one ICD is wanted and none matches.
        :raises MultipleFoundError: If one ICD is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one ICD is wanted
            beside a limit or a cursor.
        """
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            order=order,
            limit=limit,
            after=after,
            include_uses=include_uses,
        )
        res = self._client.send("/icd/retrieve", req, RetrieveResponse)
        return sole("ICD", req, res.icds) if single else res.icds
