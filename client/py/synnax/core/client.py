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


class _RenameRequest(BaseModel):
    name: str


class Client:
    """Client for the name of a Synnax Core."""

    _client: UnaryClient

    def __init__(self, transport: UnaryClient) -> None:
        self._client = transport

    def rename(self, name: str) -> None:
        """Gives the Core a name, in place of any that it holds. Each client reads it
        from its connection state on the next check. Anyone who can reach the Core sees
        the name before a login, so do not put a secret in it.

        :param name: The new name.
        :raises ValidationError: If the name is empty or longer than 256 characters.
        :raises AccessDenied: If the caller lacks permission to name the Core.
        """
        self._client.send("/core/rename", _RenameRequest(name=name), Empty)
