#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This script deletes a LabJack device from Synnax.

If the device is not found, the script exits with an appropriate message.
Otherwise, it prompts for confirmation before deleting.

Before running this example:
1. Start the Synnax Driver (if not already running).

2. Log in to Synnax (if not already logged in):
   uv run sy login

3. Run this script:
   uv run python examples/labjack/delete_device.py

Note: You do NOT need the LabJack device connected to delete the device registration.
      This script only removes the device registration from Synnax.

Configuration:
    Modify the constants below to match your LabJack device name.
"""

import synnax as sy
from examples.common import registration

# Configuration
DEVICE_NAME = "My LabJack T7"

# Connect to Synnax
client = sy.Synnax()


def describe(device: sy.labjack.device.Device) -> list[str]:
    return [
        f"- Name: {device.name}",
        f"- Model: {device.model}",
        f"- Serial: {device.serial}",
        f"- Connection: {device.connection}",
        "",
        "⚠ Synnax refuses to delete a device that a task uses. Delete its tasks first.",
    ]


registration.delete(
    title="LabJack Device Deletion Script",
    noun="device",
    name=DEVICE_NAME,
    details=[f"Target Device Name: {DEVICE_NAME}"],
    find=lambda: next(iter(client.labjack.devices.retrieve(name=[DEVICE_NAME])), None),
    describe=describe,
    remove=lambda device: client.labjack.devices.delete(device.key),
    deleted=[
        "",
        "The LabJack device has been disconnected from Synnax.",
        "",
        "To reconnect, run: uv run python examples/labjack/connect_device.py",
    ],
)
