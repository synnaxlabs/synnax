#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Mapping
from typing import Any, Literal, overload
from uuid import UUID, uuid4

from pydantic import BaseModel, Field
from pydantic_core import to_jsonable_python

from freighter import Empty, UnaryClient
from synnax.exceptions import ValidationError
from synnax.rack import Key as RackKey
from synnax.resource import ID, CrudeID
from synnax.secret import actions_gen
from synnax.secret.payload import New, NewFile, NewStored
from synnax.secret.types_gen import (
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Secret,
    Where,
    WhereInput,
)
from synnax.task import Command, Key as TaskKey
from synnax.util import DeleteRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize
from x.sensitive import SensitiveModel


class _CreateRequest(SensitiveModel):
    secrets: list[New]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    secrets: list[Secret]


class _DispatchRequest(SensitiveModel):
    key: Key
    dispatch_key: str = ""
    actions: list[actions_gen.Action] = Field(repr=False)


class _GrantCreateRequest(BaseModel):
    subject: ID
    secrets: list[Key]
    certificates: list[UUID]
    command: Command


class _GrantCreateResponse(BaseModel):
    grant: UUID


class Client:
    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self,
        *,
        name: str,
        value: str,
        rename_if_taken: bool = ...,
    ) -> Secret: ...

    @overload
    def create(
        self,
        *,
        name: str,
        filename: str,
        rack: RackKey,
        rename_if_taken: bool = ...,
    ) -> Secret: ...

    @overload
    def create(
        self,
        secrets: New,
        *,
        rename_if_taken: bool = ...,
    ) -> Secret: ...

    @overload
    def create(
        self,
        secrets: list[New],
        *,
        rename_if_taken: bool = ...,
    ) -> list[Secret]: ...

    def create(
        self,
        secrets: New | list[New] | None = None,
        *,
        name: str | None = None,
        value: str | None = None,
        filename: str | None = None,
        rack: RackKey | None = None,
        rename_if_taken: bool = False,
    ) -> Secret | list[Secret]:
        """Creates secrets.

        :param secrets: A secret or a list of them. When omitted, a stored secret is
            created from ``name`` and ``value``, or a file secret from ``name``,
            ``filename``, and ``rack``.
        :param name: The name of the secret when ``secrets`` is omitted.
        :param value: The value of a stored secret. No client can read it back.
        :param filename: The name of a file secret's file in the secrets folder of
            its rack.
        :param rack: The key of the rack that reads the file of a file secret.
        :param rename_if_taken: Whether a secret whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created secret, or a list when ``secrets`` is a list. Values are
            never returned.
        :raises ValidationError: If ``secrets`` is omitted and the keyword arguments do
            not give a name and exactly one of a value or a filename and rack, or if a
            secret with one of the keys exists.
        :raises PathError: If a secret is not valid, such as a stored secret without a
            value, a filename that is a path, or a rack that does not exist.
        :raises AccessDenied: If the caller cannot create secrets.
        """
        is_single = not isinstance(secrets, list)
        if secrets is None:
            if (
                name is not None
                and value is not None
                and filename is None
                and rack is None
            ):
                secrets = NewStored(name=name, value=value)
            elif (
                name is not None
                and filename is not None
                and rack is not None
                and value is None
            ):
                secrets = NewFile(name=name, filename=filename, rack=rack)
            else:
                raise ValidationError(
                    "A secret needs a name and exactly one of a value or a filename "
                    "and rack."
                )
        req = _CreateRequest(
            secrets=normalize(secrets), rename_if_taken=rename_if_taken
        )
        res = self._client.send("/secret/create", req, _CreateResponse)
        return res.secrets[0] if is_single else res.secrets

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes secrets. Unknown keys are ignored.

        :param keys: The keys of the secrets to delete.
        :raises ValidationError: If a resource uses one of the secrets.
        :raises AccessDenied: If the caller cannot delete one of the secrets.
        """
        self._client.send(
            "/secret/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def rename(self, key: Key, name: str) -> None:
        """Renames a secret.

        :param key: The key of the secret to rename.
        :param name: The new name for the secret.
        :raises PathError: If the name is empty or has whitespace at an end.
        :raises NotFoundError: If no secret has the given key.
        :raises AccessDenied: If the caller cannot update the secret.
        """
        action = actions_gen.set(actions_gen.SetPayload(path=["name"], value=name))
        req = _DispatchRequest(key=key, actions=[action])
        self._client.send("/secret/dispatch", req, Empty)

    def replace_value(self, key: Key, value: str) -> None:
        """Replaces the value of a stored secret. No client receives the value.

        :param key: The key of the secret.
        :param value: The new plain text value.
        :raises ValidationError: If the value is empty or the secret is a file secret.
        :raises NotFoundError: If no secret has the given key.
        :raises AccessDenied: If the caller cannot update the secret.
        """
        action = actions_gen.replace_value(actions_gen.ReplaceValuePayload(value=value))
        req = _DispatchRequest(key=key, actions=[action])
        self._client.send("/secret/dispatch", req, Empty)

    def grant(
        self,
        subject: CrudeID,
        secrets: Key | list[Key],
        *,
        task: TaskKey,
        type_: str,
        args: Mapping[str, object] | None = None,
        certificates: UUID | list[UUID] | None = None,
    ) -> UUID:
        """Lets a subject run a command once with secrets, within a minute, such as
        for a rack to test a connection before the device that uses them is saved.
        The rack runs this command, not the arguments of the command that carries the
        grant.

        :param subject: The resource ID of the subject. Only racks can be subjects.
        :param secrets: The keys of the secrets that the subject reads. The private
            key of a stored certificate is a secret.
        :param task: The key of the task that runs the command. It must be on the
            subject rack.
        :param type_: The type of the command.
        :param args: The arguments of the command.
        :param certificates: The keys of the file certificates that the subject reads.
            Each must be a file of the subject rack.
        :returns: The key of the grant to send to the task with the command.
        :raises NotFoundError: If no secret or certificate has one of the keys, or the
            task does not exist.
        :raises ValidationError: If the task or a certificate is not on the subject
            rack.
        :raises AccessDenied: If the caller cannot create devices, or cannot retrieve
            the task of the command or one of the secrets or certificates.
        """
        command = Command(
            task=task,
            type=type_,
            key=str(uuid4()),
            args=to_jsonable_python(args) if args is not None else {},
        )
        req = _GrantCreateRequest(
            subject=ID(subject),
            secrets=normalize(secrets),
            certificates=normalize(certificates) if certificates is not None else [],
            command=command,
        )
        return self._client.send(
            "/secret/grant/create", req, _GrantCreateResponse
        ).grant

    @overload
    def retrieve(self, key: Key, *, include_uses: bool = ...) -> Secret: ...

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
        include_uses: bool = ...,
        one: bool = ...,
    ) -> Secret: ...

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
        include_uses: bool = ...,
        one: bool = ...,
    ) -> Secret: ...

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
        include_uses: bool = ...,
        one: bool = ...,
    ) -> Secret: ...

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
        include_uses: bool = ...,
        one: Literal[True],
    ) -> Secret: ...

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
        include_uses: bool = ...,
        one: Literal[False] = ...,
    ) -> list[Secret]: ...

    def retrieve(
        self,
        key: filter.SetInput[Key] | None = None,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        include_uses: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Secret | list[Secret]:
        """Retrieves secrets, without their values. With no arguments, retrieves every
        secret.

        Each filter field takes a value, a list of values, or an operator, and a secret
        must match every field. A plain ``key``, by position or by keyword, or a plain
        ``handle`` or ``name`` returns one secret.

        :param key: Keeps secrets with this key.
        :param handle: Keeps secrets with this handle.
        :param name: Keeps secrets with this name.
        :param and_: Keeps secrets that match every filter in the list.
        :param or_: Keeps secrets that match any filter in the list.
        :param not_: Keeps secrets that do not match the filter.
        :param where: A filter tree that the secrets must also match.
        :param keys: Keeps secrets with one of these keys.
        :param search_term: Keeps the secrets whose names match, closest match first.
        :param limit: The most secrets to return.
        :param order: The order of the secrets. Defaults to no set order.
        :param after: Retrieves the secrets past this position in the order: the key of
            the last secret of the page before, and its value of the order field.
        :param include_uses: Whether to fill each secret's uses with the resource IDs of
            the resources that use it and that the caller can read. Secrets come back
            with no uses when false.
        :param one: Returns one secret for any filter.
        :returns: One secret for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of secrets. The list leaves out keys that
            no secret has.
        :raises NotFoundError: If one secret is wanted and none matches.
        :raises MultipleFoundError: If one secret is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one secret is wanted
            beside a limit or a cursor.
        :raises AccessDenied: If the caller cannot retrieve one of the secrets.
        """
        if key is not None:
            fields["key"] = key
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
            include_uses=include_uses,
        )
        res = self._client.send("/secret/retrieve", req, RetrieveResponse)
        return sole("secret", req, res.secrets) if single else res.secrets
