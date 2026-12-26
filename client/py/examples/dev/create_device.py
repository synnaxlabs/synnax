#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


"""Creates simulated NI and LabJack devices, so the Console shows them with no
hardware."""

from uuid import uuid4

import synnax as sy
from synnax import labjack, ni

client = sy.Synnax()

rack_key = client.racks.retrieve()[0].key
print(f"Using rack: {rack_key}")

client.ni.devices.create(
    [
        ni.device.Device(
            rack=rack_key,
            name="PXI-6255",
            resource_name=str(uuid4()),
            alias="Dev1",
            model="PXI-6255",
        ),
        ni.device.Device(
            rack=rack_key,
            name="USB-6000",
            resource_name=str(uuid4()),
            alias="Dev2",
            model="USB-6000",
        ),
    ],
    rename_if_taken=True,
)

ports_by_serial: list[tuple[int, labjack.device.Ports]] = [
    (440010001, labjack.device.T4Ports()),
    (470010001, labjack.device.T7Ports()),
    (480010001, labjack.device.T8Ports()),
]
client.labjack.devices.create(
    [
        labjack.device.Device(
            rack=rack_key,
            name=f"LabJack {ports.model.upper()}",
            serial=serial,
            connection="LJM_ctUSB",
            model=ports.model,
            ports=ports,
        )
        for serial, ports in ports_by_serial
    ],
    rename_if_taken=True,
)

# A cDAQ chassis shows in the Console's resource tree with its modules under it.
chassis = client.ni.chassis.create(
    ni.chassis.Chassis(
        rack=rack_key,
        name="cDAQ-9178 (Sim)",
        resource_name=str(uuid4()),
        model="cDAQ-9178",
    ),
    rename_if_taken=True,
)
print(f"Created chassis: {chassis.name} (key={chassis.key})")

for model, alias in [
    ("NI 9205", "cDAQ1Mod1"),
    ("NI 9263", "cDAQ1Mod2"),
    ("NI 9401", "cDAQ1Mod3"),
]:
    mod = client.ni.devices.create(
        ni.device.Device(
            rack=rack_key,
            name=f"{model} (Sim)",
            resource_name=str(uuid4()),
            alias=alias,
            model=model,
            chassis=chassis.key,
        ),
        rename_if_taken=True,
    )
    print(f"  Created module: {mod.name}")

standalone = client.ni.devices.create(
    ni.device.Device(
        rack=rack_key,
        name="USB-6289 (Sim)",
        resource_name=str(uuid4()),
        alias="Dev3",
        model="USB-6289",
    ),
    rename_if_taken=True,
)
print(f"  Created standalone: {standalone.name}")
