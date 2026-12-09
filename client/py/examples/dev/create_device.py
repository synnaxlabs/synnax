#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import random

import synnax as sy
from x.strings import random_name

client = sy.Synnax()

# Each run adds a suffix to its names and picks new serial numbers, so the runs do not
# clash.
suffix = random_name()

rack_key = client.racks.retrieve()[0].key
print(f"Using rack: {rack_key}")

labjacks: list[tuple[sy.labjack.device.Model, sy.labjack.device.Ports]] = [
    (sy.labjack.device.MODEL_T4, sy.labjack.device.T4Ports()),
    (sy.labjack.device.MODEL_T7, sy.labjack.device.T7Ports()),
    (sy.labjack.device.MODEL_T8, sy.labjack.device.T8Ports()),
]

client.labjack.devices.create(
    [
        sy.labjack.device.Device(
            rack=rack_key,
            name=f"LabJack {model} ({suffix})",
            serial=random.randint(1, 2**32 - 1),
            connection=sy.labjack.device.CONNECTION_USB,
            model=model,
            ports=ports,
        )
        for model, ports in labjacks
    ]
)

# A cDAQ chassis shows as an expandable node in the Console's resource tree, with its
# modules nested under it.
chassis = client.ni.chassis.create(
    sy.ni.chassis.Chassis(
        rack=rack_key,
        name=f"cDAQ-9178 ({suffix})",
        resource_name="cDAQ1",
        model="cDAQ-9178",
    )
)
print(f"Created chassis: {chassis.name} (key={chassis.key})")

modules = [("NI 9205", "cDAQ1Mod1"), ("NI 9263", "cDAQ1Mod2"), ("NI 9401", "cDAQ1Mod3")]
for mod in client.ni.devices.create(
    [
        sy.ni.device.Device(
            rack=rack_key,
            name=f"{model} ({suffix})",
            model=model,
            resource_name=resource_name,
            alias=resource_name,
            chassis=chassis.key,
        )
        for model, resource_name in modules
    ]
):
    print(f"  Created module: {mod.name}")

# A device with no chassis shows at the rack level.
standalone = client.ni.devices.create(
    sy.ni.device.Device(
        rack=rack_key,
        name=f"USB-6289 ({suffix})",
        model="USB-6289",
        resource_name="Dev1",
        alias="Dev1",
    )
)
print(f"  Created standalone: {standalone.name}")
