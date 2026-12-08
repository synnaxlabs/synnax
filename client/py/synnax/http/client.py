#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from freighter import UnaryClient
from synnax.http import server


class Client:
    """The clients of the HTTP resources in a Core."""

    servers: server.Client
    """Creates, retrieves, edits, and deletes HTTP servers."""

    def __init__(self, *, client: UnaryClient) -> None:
        self.servers = server.Client(client=client)
