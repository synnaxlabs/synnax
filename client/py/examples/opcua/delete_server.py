#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This script deletes the OPC UA test server device from Synnax.

If the device is not found, the script exits with an appropriate message.
Otherwise, it prompts for confirmation before deleting.

Before running this example:
1. Log in to Synnax (if not already logged in):
   uv run sy login

2. Run this script:
   uv run python examples/opcua/delete_server.py

   For the TLS-encrypted server:
   uv run python examples/opcua/delete_server.py --tls

Note: You do NOT need the OPC UA test server running to delete the device.
      This script only removes the device registration from Synnax.
"""

import synnax as sy
from examples.common import registration
from examples.opcua import parse_device_name

DEVICE_NAME = parse_device_name("Delete an OPC UA server from Synnax", verb="Delete")

# Connect to Synnax
client = sy.Synnax()


def describe(server: sy.opcua.server.Server) -> list[str]:
    return [
        f"- Name: {server.name}",
        f"- Key: {server.key}",
        f"- Endpoint: {server.connection.endpoint}",
    ]


registration.delete(
    title="OPC UA Server Deletion Script",
    noun="device",
    name=DEVICE_NAME,
    details=[f"Target Device Name: {DEVICE_NAME}"],
    find=lambda: next(iter(client.opcua.servers.retrieve(name=[DEVICE_NAME])), None),
    describe=describe,
    remove=lambda server: client.opcua.servers.delete(server.key),
    deleted=["", "The OPC UA server has been disconnected from Synnax."],
)
