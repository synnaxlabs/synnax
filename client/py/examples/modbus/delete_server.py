#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This script deletes a Modbus TCP server from Synnax.

If the server is not found, the script exits with an appropriate message.
Otherwise, it prompts for confirmation before deleting.

Before running this example:
1. Start the Synnax Driver (if not already running).

2. Log in to Synnax (if not already logged in):
   uv run sy login

3. Run this script:
   uv run python examples/modbus/delete_server.py

Note: You do NOT need the Modbus TCP server running to delete the server registration.
      This script only removes the server registration from Synnax.

Configuration:
    Modify the constants below to match your Modbus server name.
"""

import synnax as sy
from examples.common import registration

# Configuration
DEVICE_NAME = "Modbus Server"

# Connect to Synnax
client = sy.Synnax()

registration.delete(
    title="Modbus TCP Server Deletion Script",
    noun="server",
    name=DEVICE_NAME,
    details=[f"Target Server Name: {DEVICE_NAME}"],
    find=lambda: next(iter(client.modbus.servers.retrieve(name=[DEVICE_NAME])), None),
    describe=lambda server: [f"- Name: {server.name}", f"- Key: {server.key}"],
    remove=lambda server: client.modbus.servers.delete(server.key),
    deleted=["", "The Modbus server has been disconnected from Synnax."],
)
