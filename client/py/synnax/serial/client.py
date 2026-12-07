#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from freighter import UnaryClient
from synnax.serial.port.client import Client as PortClient


class Client:
    """Groups the clients of the serial resources."""

    ports: PortClient

    def __init__(self, *, client: UnaryClient) -> None:
        self.ports = PortClient(client=client)
