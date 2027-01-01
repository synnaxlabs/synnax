#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel, Field

from freighter import Empty, UnaryClient
from synnax import resource
from synnax.auth.apikey.types_gen import (
    APIKey,
    AtExpiry,
    Expiry,
    Key,
    LifetimeExpiry,
    LongestExpiry,
)
from synnax.telem import TimeSpan, Timestamp
from synnax.util import DeleteRequest
from x.sensitive import SensitiveModel


class _CreateRequest(BaseModel):
    subject: resource.ID | None = None
    name: str
    expiry: Expiry = LongestExpiry()


def _resolve(expiry: Expiry | TimeSpan | Timestamp | None) -> Expiry:
    if expiry is None:
        return LongestExpiry()
    if isinstance(expiry, Timestamp):
        return AtExpiry(value=expiry)
    if isinstance(expiry, TimeSpan):
        return LifetimeExpiry(value=expiry)
    return expiry


class _CreateResponse(SensitiveModel):
    token: str = Field(repr=False)
    key: APIKey


class _RetrieveRequest(BaseModel):
    subjects: list[resource.ID] = []


class _RetrieveResponse(BaseModel):
    keys: list[APIKey] = []


class _MethodsResponse(BaseModel):
    api_key_max_lifetime: TimeSpan = TimeSpan.ZERO


_CREATE_ENDPOINT = "/auth/api-key/create"
_RETRIEVE_ENDPOINT = "/auth/api-key/retrieve"
_DELETE_ENDPOINT = "/auth/api-key/delete"
_METHODS_ENDPOINT = "/auth/methods"


class Client:
    """Creates, lists, and deletes API keys."""

    _client: UnaryClient

    def __init__(self, transport: UnaryClient) -> None:
        self._client = transport

    def create(
        self,
        name: str,
        subject: resource.ID | None = None,
        expiry: Expiry | TimeSpan | Timestamp | None = None,
    ) -> tuple[str, APIKey]:
        """Creates an API key for the subject, or for the caller when none is given.

        :param expiry: when the key stops logging in: a TimeSpan lifetime, a Timestamp,
            or an Expiry. Defaults to the longest the Core allows: its lifetime limit
            from now, or never when it sets no limit.
        :returns: the token to log in with, the only copy of its secret, and the key.
        :raises AccessDenied: if the caller may not create a key for the subject.
        :raises NotFoundError: if the subject does not exist.
        :raises ValidationError: if the name is empty or has whitespace at an end, a
            lifetime is not positive, a time is not in the future, or either is past the
            Core's lifetime limit.
        """
        res = self._client.send(
            _CREATE_ENDPOINT,
            _CreateRequest(
                subject=subject,
                name=name,
                expiry=_resolve(expiry),
            ),
            _CreateResponse,
        )
        return res.token, res.key

    def retrieve_max_lifetime(self) -> TimeSpan | None:
        """Retrieves the Core's limit on the lifetime of a new API key.

        :returns: The limit, or None when the Core sets none.
        """
        res = self._client.send(_METHODS_ENDPOINT, Empty(), _MethodsResponse)
        return None if res.api_key_max_lifetime == 0 else res.api_key_max_lifetime

    def retrieve(self, subjects: list[resource.ID] | None = None) -> list[APIKey]:
        """Lists the caller's API keys, or those of the given subjects when the caller
        may retrieve them.
        """
        res = self._client.send(
            _RETRIEVE_ENDPOINT,
            _RetrieveRequest(subjects=subjects or []),
            _RetrieveResponse,
        )
        return res.keys

    def delete(self, *keys: Key) -> None:
        """Deletes API keys and ends their sessions. Unknown keys are ignored."""
        self._client.send(_DELETE_ENDPOINT, DeleteRequest[Key](keys=list(keys)), Empty)
