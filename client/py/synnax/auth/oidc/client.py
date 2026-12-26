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
from synnax.auth.oidc import invite
from synnax.auth.oidc.types_gen import Link, LinkKey
from synnax.auth.types_gen import OIDCCredentials
from x.sensitive import SensitiveModel


class _LinkRequest(SensitiveModel):
    credentials: OIDCCredentials = Field(repr=False)


class _LinkResponse(BaseModel):
    link: Link


class _RetrieveRequest(BaseModel):
    subjects: list[resource.ID] = []


class _RetrieveResponse(BaseModel):
    links: list[Link] = []


class _UnlinkRequest(BaseModel):
    keys: list[LinkKey] = []


_LINK_ENDPOINT = "/auth/oidc/link"
_RETRIEVE_ENDPOINT = "/auth/oidc/retrieve"
_UNLINK_ENDPOINT = "/auth/oidc/unlink"


class Client:
    """Links, lists, and removes the OpenID Connect provider accounts linked to users.
    Its invites client lets users without a session link one or set a first password.
    """

    _client: UnaryClient
    invites: invite.Client

    def __init__(self, transport: UnaryClient) -> None:
        self._client = transport
        self.invites = invite.Client(transport)

    def link(self, credentials: OIDCCredentials) -> Link:
        """Links the provider account that the credentials prove to the caller, so the
        account can log in as the caller.

        :raises AuthError: if the provider rejects the credentials.
        :raises ProviderLinked: if the caller already has an account of the provider
            linked.
        :raises AccountLinked: if the account is linked to another user.
        :raises ValidationError: if the Core does not accept the oidc method, or if the
            caller is not a user.
        """
        res = self._client.send(
            _LINK_ENDPOINT, _LinkRequest(credentials=credentials), _LinkResponse
        )
        return res.link

    def retrieve(self, subjects: list[resource.ID] | None = None) -> list[Link]:
        """Lists the caller's provider links, or those of the given users when the
        caller may retrieve them.

        :raises AccessDenied: if the caller may not retrieve another user's links.
        """
        res = self._client.send(
            _RETRIEVE_ENDPOINT,
            _RetrieveRequest(subjects=subjects or []),
            _RetrieveResponse,
        )
        return res.links

    def unlink(self, *keys: LinkKey) -> None:
        """Removes provider links and ends their sessions. Unknown keys are ignored.

        :raises AccessDenied: if the caller may not remove another user's links.
        """
        self._client.send(_UNLINK_ENDPOINT, _UnlinkRequest(keys=list(keys)), Empty)
