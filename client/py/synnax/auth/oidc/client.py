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
from synnax.auth.oidc import invite
from synnax.auth.oidc.types_gen import Link, LinkKey


class _RetrieveRequest(BaseModel):
    subjects: list[resource.ID] = []


class _RetrieveResponse(BaseModel):
    links: list[Link] = []


class _UnlinkRequest(BaseModel):
    keys: list[LinkKey] = []


_RETRIEVE_ENDPOINT = "/auth/oidc/retrieve"
_UNLINK_ENDPOINT = "/auth/oidc/unlink"


class Client:
    """Lists and removes the OpenID Connect provider accounts linked to users. Its
    invites client lets users without a session link one or set a first password.
    """

    _client: UnaryClient
    invites: invite.Client

    def __init__(self, transport: UnaryClient) -> None:
        self._client = transport
        self.invites = invite.Client(transport)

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
