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

import sys

import synnax as sy
from x import net

# Configuration
DEVICE_NAME = "HTTP Server"
HOST = "127.0.0.1"
PORT = 8081

# Connect to Synnax
client = sy.Synnax()

print("=" * 70)
print("HTTP Server Connection Script")
print("=" * 70)
print(f"Target Server Name: {DEVICE_NAME}")
print(f"Address: {HOST}:{PORT}")
print()

# Check if server already exists
existing = client.http.servers.retrieve(name=[DEVICE_NAME])

if existing:
    print("✓ Server already connected!")
    print(f"- Name: {existing[0].name}")
    print(f"- Key: {existing[0].key}")
    print(f"- Address: {existing[0].address.host}:{existing[0].address.port}")
    print()
    print("No action needed - server is ready to use.")
    print("=" * 70)
    sys.exit(0)

# Server not found - prompt user for connection method
print("Server not found")
print()
print("Would you like to connect automatically? [Y/N]: ", end="", flush=True)

try:
    response = input().strip().lower()
except (KeyboardInterrupt, EOFError):
    print("\n")
    response = "n"

if response in ("", "y", "yes"):
    print()
    print("Connecting to HTTP server...")

    try:
        # Get the embedded rack (local driver rack)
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

        print("✓ Server connected successfully!")
        print(f"  - Name: {created.name}")
        print(f"  - Key: {created.key}")
        print(f"  - Address: {HOST}:{PORT}")
        print(f"  - Rack: {rack.name}")
        print()
        print("Server is ready to use.")
        print("=" * 70)
        sys.exit(0)

    except Exception as e:
        print(f"✗ Failed to connect server: {e}")
        print()
        print("Please try connecting manually (see instructions below).")
        response = "n"  # Fall through to manual instructions

if response in ("n", "no") or response not in ("", "y", "yes"):
    # Manual connection instructions
    print()
    print("To connect manually:")
    print("1. Open the Synnax Console")
    print("2. Add a new HTTP server:")
    print(f"   - Name: {DEVICE_NAME}")
    print(f"   - Address: {HOST}:{PORT}")
    print("=" * 70)
    sys.exit(1)
