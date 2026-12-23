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
from synnax import resource, user
from synnax.auth.oidc.invite.types_gen import Invite, Key
from x.sensitive import SensitiveModel


class _CreateRequest(BaseModel):
    user: user.Key


class _CreateResponse(SensitiveModel):
    token: str = Field(repr=False)
    invite: Invite


class _RetrieveRequest(BaseModel):
    subjects: list[resource.ID] = []


class _RetrieveResponse(BaseModel):
    invites: list[Invite] = []


class _DeleteRequest(BaseModel):
    keys: list[Key] = []


_CREATE_ENDPOINT = "/auth/oidc/invite/create"
_RETRIEVE_ENDPOINT = "/auth/oidc/invite/retrieve"
_DELETE_ENDPOINT = "/auth/oidc/invite/delete"


class Client:
    """Creates, lists, and revokes invites."""

    _client: UnaryClient

    def __init__(self, transport: UnaryClient) -> None:
        self._client = transport

    def create(self, key: user.Key) -> tuple[str, Invite]:
        """Invites the user with the given key. The new invite replaces the one the
        user holds.

        :returns: the token that redeems the invite, the only copy of its secret, and
            the invite.
        :raises ValidationError: if the Core accepts neither the oidc nor the password
            method, if it accepts only passwords and the user already has one, or if
            the user does not exist.
        :raises AccessDenied: if the caller may not invite another user.
        """
        res = self._client.send(
            _CREATE_ENDPOINT, _CreateRequest(user=key), _CreateResponse
        )
        return res.token, res.invite

    def retrieve(self, subjects: list[resource.ID] | None = None) -> list[Invite]:
        """Lists the caller's live invites, or those of the given users when the
        caller may retrieve them. An invite never holds its token.

        :raises AccessDenied: if the caller may not retrieve another user's invites.
        """
        res = self._client.send(
            _RETRIEVE_ENDPOINT,
            _RetrieveRequest(subjects=subjects or []),
            _RetrieveResponse,
        )
        return res.invites

    def delete(self, *keys: Key) -> None:
        """Revokes invites. Unknown keys are ignored.

        :raises AccessDenied: if the caller may not revoke another user's invite.
        """
        self._client.send(_DELETE_ENDPOINT, _DeleteRequest(keys=list(keys)), Empty)
