#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax import resource
from synnax.auth.apikey.types_gen import APIKey, Key
from x.telem import CrudeTimeStamp, TimeSpan, TimeStamp


class _CreateRequest(BaseModel):
    subject: resource.ID | None = None
    name: str
    expires: Timestamp


class _CreateResponse(BaseModel):
    token: str
    key: APIKey


class _RetrieveRequest(BaseModel):
    subjects: list[resource.ID] = []


class _RetrieveResponse(BaseModel):
    keys: list[APIKey] = []


class _DeleteRequest(BaseModel):
    keys: list[Key] = []


class Lifetime(BaseModel):
    """The Core's limit on the lifetime of a new key, with the clock skew to the Core.

    :param max: the longest lifetime of a new key.
    :param skew: how far the Core's clock runs ahead of this client's. Negative when
        behind.
    :param uncertainty: how far off skew can be: half the round trip that measured it.
    """

    max: TimeSpan
    skew: TimeSpan
    uncertainty: TimeSpan


def measure(
    max: TimeSpan, sent: TimeStamp, received: TimeStamp, core: TimeStamp
) -> Lifetime:
    """Measures the skew to the Core from one request, as NTP does, from the local
    time before the request, the local time after the response, and the Core's time
    in the response.
    """
    half = TimeSpan((received - sent) // 2)
    return Lifetime(max=max, skew=TimeSpan(core - (sent + half)), uncertainty=half)


def longest_expiry(
    lifetime: Lifetime | None, now: TimeStamp | None = None
) -> TimeStamp:
    """Returns the latest expiry that the Core accepts for a key created at now:
    TimeStamp.MAX when lifetime is None, else the Core's time plus the limit, less the
    uncertainty of the skew.
    """
    if lifetime is None:
        return TimeStamp.MAX
    now = TimeStamp.now() if now is None else now
    return TimeStamp(now + lifetime.skew + lifetime.max - lifetime.uncertainty)


_CREATE_ENDPOINT = "/auth/api-key/create"
_RETRIEVE_ENDPOINT = "/auth/api-key/retrieve"
_DELETE_ENDPOINT = "/auth/api-key/delete"


class Client:
    """Creates, lists, and deletes API keys."""

    _client: UnaryClient

    def __init__(self, transport: UnaryClient) -> None:
        self._client = transport

    def create(
        self,
        name: str,
        subject: resource.ID | None = None,
        expires: CrudeTimestamp = Timestamp.MAX,
    ) -> tuple[str, APIKey]:
        """Creates an API key for the subject, or for the caller when none is given.

        :param expires: when the key stops logging in. Defaults to TimeStamp.MAX,
            which never expires. A Core with a lifetime limit refuses that default: use
            longest_expiry.
        :returns: the token to log in with, the only copy of its secret, and the key.
        :raises AccessDenied: if the caller may not create a key for the subject.
        :raises NotFoundError: if the subject does not exist.
        :raises ValidationError: if the name is empty, or expires is not in the
            future or is later than the Core's lifetime limit allows.
        """
        res = self._client.send(
            _CREATE_ENDPOINT,
            _CreateRequest(
                subject=subject,
                name=name,
                expires=Timestamp(expires),
            ),
            _CreateResponse,
        )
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
