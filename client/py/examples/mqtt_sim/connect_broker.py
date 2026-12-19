#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This script connects an MQTT broker to Synnax.

MQTT tasks run on the Driver inside the Core, so the broker goes on the rack of that
Driver. If the broker is already connected, the script exits.

Before running this example:
1. Start the mock MQTT plant (or use your own broker):
   uv run python examples/mqtt_sim/server.py

2. Log in to Synnax (if not already logged in):
   uv run sy login

3. Run this script:
   uv run python examples/mqtt_sim/connect_broker.py

Configuration:
    Modify the constants below to match your broker.
"""

import sys

import synnax as sy
from x import net

BROKER_NAME = "MQTT Broker"
HOST = "127.0.0.1"
PORT = 1884

client = sy.Synnax()

try:
    existing = client.mqtt.brokers.retrieve(name=BROKER_NAME)
    print(f"Broker already connected: {existing.name} ({existing.address})")
    sys.exit(0)
except sy.NotFoundError:
    pass

rack = client.racks.retrieve(integration=sy.mqtt.INTEGRATION)[0]
print(f"Using rack: {rack.name} (key={rack.key})")
broker = client.mqtt.brokers.create(
    sy.mqtt.broker.Broker(
        rack=rack.key, name=BROKER_NAME, address=net.Address(host=HOST, port=PORT)
    )
)
print(f"Connected broker {broker.name} at {HOST}:{PORT}")
