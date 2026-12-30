#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This script connects to the Modbus TCP test server by registering it in Synnax.

If the server is already connected, the script exits successfully.
Otherwise, it prompts to create a new Modbus server connection automatically.

Before running this example:
1. Start the Synnax Driver (if not already running).

2. Start the Modbus TCP test server:
   uv run python examples/modbus/server.py

3. Log in to Synnax (if not already logged in):
   uv run sy login

4. Run this script:
   uv run python examples/modbus/connect_server.py

Configuration:
    Modify the constants below to match your Modbus server configuration.
"""

import synnax as sy
from examples.common import registration
from x import net

# Configuration
DEVICE_NAME = "Modbus Server"
HOST = "127.0.0.1"
PORT = 5020

client = sy.Synnax()


def create() -> list[str]:
    rack = client.racks.retrieve_embedded_rack("modbus")
    print(f"Using rack: {rack.name} (key={rack.key})")
    created = client.modbus.servers.create(
        sy.modbus.server.Server(
            rack=rack.key,
            name=DEVICE_NAME,
            connection=sy.modbus.server.TCPConnection(
                address=net.Address(host=HOST, port=PORT)
            ),
        )
    )
    return [
        f"  - Name: {created.name}",
        f"  - Key: {created.key}",
        f"  - Rack: {rack.name}",
    ]


registration.connect(
    title="Modbus TCP Server Connection Script",
    noun="server",
    target="Modbus TCP server",
    details=[f"Target Server Name: {DEVICE_NAME}", f"Host: {HOST}", f"Port: {PORT}"],
    find=lambda: next(iter(client.modbus.servers.retrieve(name=[DEVICE_NAME])), None),
    describe=lambda server: [f"- Name: {server.name}", f"- Key: {server.key}"],
    create=create,
    manual=[
        "2. Add a new Modbus server:",
        f"   - Name: {DEVICE_NAME}",
        f"   - Host: {HOST}",
        f"   - Port: {PORT}",
    ],
)
