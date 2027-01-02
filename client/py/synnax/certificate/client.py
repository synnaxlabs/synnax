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
from synnax.certificate import actions_gen
from synnax.certificate.payload import New
from synnax.certificate.types_gen import (
    Certificate,
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize
from x.sensitive import SensitiveModel


class _CreateRequest(SensitiveModel):
    certificates: list[New]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    certificates: list[Certificate]


class Client:
    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self,
        certificates: New,
        *,
        rename_if_taken: bool = ...,
    ) -> Certificate: ...

    @overload
    def create(
        self,
        certificates: list[New],
        *,
        rename_if_taken: bool = ...,
    ) -> list[Certificate]: ...

    def create(
        self,
        certificates: New | list[New],
        *,
        rename_if_taken: bool = False,
    ) -> Certificate | list[Certificate]:
        """Creates certificates.

        :param certificates: The certificates to create.
        :param rename_if_taken: Whether a certificate whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created certificates.
        :raises PathError: If a certificate has no name, a PEM does not parse, or a
            private key does not match its certificate.
        :raises ValidationError: If a certificate with one of the keys exists.
        :raises AccessDenied: If the caller may not create certificates, or create
            secrets for private keys.
        """
        is_single = not isinstance(certificates, list)
        req = _CreateRequest(
            certificates=normalize(certificates), rename_if_taken=rename_if_taken
        )
        res = self._client.send("/certificate/create", req, _CreateResponse)
        return res.certificates[0] if is_single else res.certificates

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes certificates and the secrets that the Core made for their private
        keys. A secret stays when another record uses it or when a person named it.

        :param keys: The keys of the certificates to delete.
        :raises AccessDenied: If the caller may not delete a certificate, or a secret
            that goes with it.
        """
        self._client.send(
            "/certificate/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def rename(self, key: Key, name: str) -> None:
        """Renames a certificate, and the secret of its private key when the Core named
        that secret and no other record uses it.

        :param key: The key of the certificate to rename.
        :param name: The new name for the certificate.
        :raises PathError: If the name is empty or has whitespace at an end.
        :raises NotFoundError: If no certificate has the given key.
        :raises AccessDenied: If the caller may not update the certificate, or a
            secret that takes the new name.
        """
        action = actions_gen.set(actions_gen.SetPayload(path=["name"], value=name))
        req = DispatchRequest[Key, actions_gen.Action](key=key, actions=[action])
        self._client.send("/certificate/dispatch", req, Empty)

    def replace_pem(self, key: Key, pem: str) -> None:
        """Replaces the PEM of a stored certificate.

        :param key: The key of the certificate.
        :param pem: The new certificate chain as PEM, leaf first.
        :raises ValidationError: If the PEM is invalid, the certificate is a file
            certificate, or the new leaf does not match the saved private key.
        :raises NotFoundError: If no certificate has the given key.
        :raises AccessDenied: If the caller cannot update the certificate.
        """
        action = actions_gen.replace_pem(actions_gen.ReplacePemPayload(pem=pem))
        req = DispatchRequest[Key, actions_gen.Action](key=key, actions=[action])
        self._client.send("/certificate/dispatch", req, Empty)

    @overload
    def retrieve(self, key: Key, *, include_uses: bool = ...) -> Certificate: ...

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
    ) -> Certificate: ...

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
    ) -> Certificate: ...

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
    ) -> Certificate: ...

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
    ) -> Certificate: ...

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
    ) -> list[Certificate]: ...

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
    ) -> Certificate | list[Certificate]:
        """Retrieves certificates. With no arguments, retrieves every certificate.

        Each filter field takes a value, a list of values, or an operator, and a
        certificate must match every field. A plain ``key``, by position or by keyword,
        or a plain ``handle`` or ``name`` returns one certificate.

        :param key: Keeps certificates with this key.
        :param handle: Keeps certificates with this handle.
        :param name: Keeps certificates with this name.
        :param and_: Keeps certificates that match every filter in the list.
        :param or_: Keeps certificates that match any filter in the list.
        :param not_: Keeps certificates that do not match the filter.
        :param where: A filter tree that the certificates must also match.
        :param keys: Keeps certificates with one of these keys.
        :param search_term: Keeps the certificates whose names match, closest match
            first.
        :param limit: The most certificates to return.
        :param order: The order of the certificates. Defaults to no set order.
        :param after: Retrieves the certificates past this position in the order: the
            key of the last certificate of the page before, and its value of the order
            field.
        :param include_uses: Whether to fill each certificate's uses with the resource
            IDs of the resources that use it and that the caller can read. Certificates
            come back with no uses when false.
        :param one: Returns one certificate for any filter.
        :returns: One certificate for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of certificates. The list leaves out keys
            that no certificate has.
        :raises NotFoundError: If one certificate is wanted and none matches.
        :raises MultipleFoundError: If one certificate is wanted and more than one
            matches.
        :raises ValidationError: If a filter field is None, or if one certificate is
            wanted beside a limit or a cursor.
        :raises AccessDenied: If the caller may not retrieve a matching certificate.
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
        res = self._client.send("/certificate/retrieve", req, RetrieveResponse)
        return (
            sole("certificate", req, res.certificates) if single else res.certificates
        )
