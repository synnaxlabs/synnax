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
from synnax.git.unit.types_gen import Changes, Unit


class _RetrieveResponse(BaseModel):
    units: list[Unit]


class _RetrieveChangesResponse(BaseModel):
    units: list[Changes]


class Client:
    """Tells how far each project, and the Global tier, is behind the Git branch that
    the Core follows.
    """

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    def retrieve(self) -> list[Unit]:
        """Retrieves each project that has applied a commit and that the caller may
        retrieve, and the Global tier when it has applied one.

        :returns: The units, as of the last fetch of the remote. The list is empty when
            the Core follows no branch, or did not fetch it yet.
        """
        return self._client.send("/git/unit/retrieve", Empty(), _RetrieveResponse).units


class ChangesClient:
    """Tells what the Core changed since the last commit to Git."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    def retrieve(self) -> list[Changes]:
        """Retrieves the changed files of each project, and of the Global tier.

        :returns: The units with a change. A file with a record, or a link to one, that
            the caller may not retrieve is left out.
        :raises NotFoundError: If the Core has no Git remote.
        """
        res = self._client.send(
            "/git/change/retrieve", Empty(), _RetrieveChangesResponse
        )
        return res.units
