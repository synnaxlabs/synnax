#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable

from pydantic import BaseModel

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


class _CreateResponse(BaseModel):
    token: str
    key: APIKey


class _RetrieveRequest(BaseModel):
    subjects: list[resource.ID] = []


class _RetrieveResponse(BaseModel):
    keys: list[APIKey] = []


class _RotateRequest(BaseModel):
    token: str


class _DeleteRequest(BaseModel):
    keys: list[Key] = []


_CREATE_ENDPOINT = "/auth/api-key/create"
_RETRIEVE_ENDPOINT = "/auth/api-key/retrieve"
_DELETE_ENDPOINT = "/auth/api-key/delete"
_ROTATE_ENDPOINT = "/auth/api-key/rotate"


class Client:
    """Creates, lists, rotates, and deletes API keys."""

    _client: UnaryClient
    _token: Callable[[], str]
    _on_rotate: Callable[[str], None]

    def __init__(
        self,
        transport: UnaryClient,
        token: Callable[[], str],
        on_rotate: Callable[[str], None],
    ) -> None:
        """
        :param token: returns the API key token that the client logs in with, or an
            empty string when it logs in another way.
        :param on_rotate: logs in with the new token after each rotation.
        """
        self._client = transport
        self._token = token
        self._on_rotate = on_rotate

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
        :raises ValidationError: if the name is empty, a lifetime is not positive, a
            time is not in the future, or either is past the Core's lifetime limit.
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

    def rotate(self) -> tuple[str, APIKey]:
        """Gives the API key that the client logged in with a new secret, then logs in
        with the new token, so the old token stops working. The key lasts as long as it
        did before, at most the Core's lifetime limit. When that login fails, the
        client keeps the old token, which still works, and the error is raised.

        :returns: the new token, the only copy of the new secret, and the key.
        :raises ValidationError: if the client did not log in with an API key.
        :raises AuthError: if the key has expired.
        """
        res = self._client.send(
            _ROTATE_ENDPOINT, _RotateRequest(token=self._token()), _CreateResponse
        )
        self._on_rotate(res.token)
        return res.token, res.key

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
        self._client.send(_DELETE_ENDPOINT, _DeleteRequest(keys=list(keys)), Empty)
