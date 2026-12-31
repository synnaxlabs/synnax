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
from synnax.git import remote, unit


class _PushResponse(BaseModel):
    push: remote.Push


class Client:
    """The clients of the Git resources in a Core, and the push to its Git remote."""

    _client: UnaryClient

    remotes: remote.Client
    """Connects the Core to the Git repository of its configuration."""
    units: unit.Client
    """Tells how far each project, and the Global tier, is behind Git."""

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client
        self.remotes = remote.Client(client=client)
        self.units = unit.Client(client=client)

    def push(self) -> remote.Push:
        """Pushes the commits of the Core to the Git remote, with the caller as the
        author.

        When the branch on the Git host has other commits, the Core merges them first.
        When both sides changed the same file, or the host protects the branch, the
        commits go to a new branch.

        :returns: What became of the push.
        :raises NotFoundError: If the Core has no Git remote.
        :raises AccessDenied: If the caller cannot update the Git remote.
        """
        return self._client.send("/git/push", Empty(), _PushResponse).push
