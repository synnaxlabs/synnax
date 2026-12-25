#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import UUID

from pydantic import BaseModel, Field

from freighter import Empty, UnaryClient
from synnax.license.types_gen import Info
from x.sensitive import SensitiveModel


class _ActivateRequest(SensitiveModel):
    key: str = Field(repr=False)


class _DeactivateRequest(BaseModel):
    jti: UUID


_RETRIEVE_ENDPOINT = "/license/retrieve"
_ACTIVATE_ENDPOINT = "/license/activate"
_DEACTIVATE_ENDPOINT = "/license/deactivate"


class Client:
    """Client for the license of a Synnax Core."""

    _client: UnaryClient

    def __init__(self, transport: UnaryClient) -> None:
        self._client = transport

    def retrieve(self) -> Info:
        """Retrieves the Core's license state.

        :returns: The state, the machine fingerprint, and the license that applies.
        """
        return self._client.send(_RETRIEVE_ENDPOINT, Empty(), Info)

    def activate(self, key: str) -> Info:
        """Activates a license key on the Core.

        :param key: The signed license key.
        :returns: The resulting license state.
        :raises InvalidLicense: If the key cannot be verified or is malformed.
        :raises LicenseFingerprintMismatch: If the key is bound to another machine.
        :raises ExpiredLicense: If the key no longer applies.
        """
        return self._client.send(_ACTIVATE_ENDPOINT, _ActivateRequest(key=key), Info)

    def deactivate(self, jti: UUID) -> Info:
        """Removes the license key with the given ID from the Core. Removing a key the
        Core does not hold changes nothing.

        :param jti: The ID of the license, as in ``License.jti``.
        :returns: The resulting license state.
        :raises AccessDenied: If the caller lacks permission to deactivate a license.
        """
        req = _DeactivateRequest(jti=jti)
        return self._client.send(_DEACTIVATE_ENDPOINT, req, Info)
