#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from freighter import UnaryClient
from synnax.udp.socket.client import Client as SocketClient


class Client:
    """Groups the clients of the UDP resources."""

    sockets: SocketClient

    def __init__(self, *, client: UnaryClient) -> None:
        self.sockets = SocketClient(client=client)
