#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This script connects to an HTTP server by registering it in Synnax.

If the server is already connected, the script exits successfully.
Otherwise, it prompts to create a new HTTP server connection automatically.

Before running this example:
1. Start the Synnax Driver (if not already running).

2. Start the mock HTTP server:
   uv run python examples/http_sim/server.py

3. Log in to Synnax (if not already logged in):
   uv run sy login

4. Run this script:
   uv run python examples/http_sim/connect_server.py

Configuration:
    Modify the constants below to match your HTTP server.
"""

import synnax as sy
from examples.common import registration
from x import net

# Configuration
DEVICE_NAME = "HTTP Server"
HOST = "127.0.0.1"
PORT = 8081

client = sy.Synnax()


def create() -> list[str]:
    rack = client.racks.retrieve_embedded_rack("http")
    print(f"Using rack: {rack.name} (key={rack.key})")
    created = client.http.servers.create(
        sy.http.server.Server(
            name=DEVICE_NAME,
            rack=rack.key,
            address=net.Address(host=HOST, port=PORT),
            transport=sy.tls.PlaintextTransport(),
            health_check=sy.http.server.HealthCheck(path="/health"),
        )
    )
    return [
        f"  - Name: {created.name}",
        f"  - Key: {created.key}",
        f"  - Address: {HOST}:{PORT}",
        f"  - Rack: {rack.name}",
    ]


registration.connect(
    title="HTTP Server Connection Script",
    noun="server",
    target="HTTP server",
    details=[f"Target Server Name: {DEVICE_NAME}", f"Address: {HOST}:{PORT}"],
    find=lambda: next(iter(client.http.servers.retrieve(name=[DEVICE_NAME])), None),
    describe=lambda server: [
        f"- Name: {server.name}",
        f"- Key: {server.key}",
        f"- Address: {server.address.host}:{server.address.port}",
    ],
    create=create,
    manual=[
        "2. Add a new HTTP server:",
        f"   - Name: {DEVICE_NAME}",
        f"   - Address: {HOST}:{PORT}",
    ],
)
