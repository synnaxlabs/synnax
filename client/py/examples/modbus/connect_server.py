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
   uv run python examples/modbus/connect_modbus_server.py

Configuration:
    Modify the constants below to match your Modbus server configuration.
"""

import sys

import synnax as sy
from x import net

# Configuration
DEVICE_NAME = "Modbus Server"
HOST = "127.0.0.1"
PORT = 5020

# Connect to Synnax
client = sy.Synnax()

print("=" * 70)
print("Modbus TCP Server Connection Script")
print("=" * 70)
print(f"Target Server Name: {DEVICE_NAME}")
print(f"Host: {HOST}")
print(f"Port: {PORT}")
print()

# Check if server already exists
existing = client.modbus.servers.retrieve(name=[DEVICE_NAME])

if existing:
    print("✓ Server already connected!")
    print(f"- Name: {existing[0].name}")
    print(f"- Key: {existing[0].key}")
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
    print("Connecting to Modbus TCP server...")

    try:
        # Get the embedded rack (local driver rack)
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

        print("✓ Server connected successfully!")
        print(f"  - Name: {created.name}")
        print(f"  - Key: {created.key}")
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
    print("2. Add a new Modbus server:")
    print(f"   - Name: {DEVICE_NAME}")
    print(f"   - Host: {HOST}")
    print(f"   - Port: {PORT}")
    print("=" * 70)
    sys.exit(1)
