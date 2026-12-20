#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from examples.can_sim import CANSim

import synnax as sy
from synnax import can
from tests.driver.bus_task import BusReadCase


class CANRead(BusReadCase[can.ReadTask]):
    """Reads the temperature and pressure of each frame that the CAN simulator sends on
    a virtual SocketCAN interface, stamped with the time the kernel received the
    frame."""

    sim_classes = [CANSim]
    task_name = "CAN Read"
    channel_prefix = "can_sim"

    def setup(self) -> None:
        if not CANSim.available():
            self.skip(f"{CANSim.interface} is missing or down on this host")
        super().setup()

    def icd(self, name: str) -> sy.ICD:
        fields: list[sy.icd.BinaryField] = [
            sy.icd.UnsignedBinaryField(
                name="temperature", start_bit=0, bit_length=16, scale=0.01
            ),
            sy.icd.UnsignedBinaryField(
                name="pressure", start_bit=16, bit_length=16, scale=0.01
            ),
        ]
        payload = sy.icd.BinaryPayload(
            identifier=sy.icd.CANIdentifier(id=CANSim.read_id), fields=fields
        )
        return sy.ICD(
            name=name, messages=[sy.icd.Message(name="reading", payload=payload)]
        )

    def task(self, *, name: str, entries: list[sy.bus.ReadEntry]) -> can.ReadTask:
        return can.ReadTask(
            name=name,
            device=self.client.can.buses.retrieve(name=self.device_name).key,
            entries=[can.ReadEntry(icd=e.icd, messages=e.messages) for e in entries],
        )

    def set_connection(self, *, simulated: bool) -> None:
        interface = CANSim.interface if simulated else "vcan-missing"
        self.client.can.buses.dispatch(
            self.client.can.buses.retrieve(name=self.device_name).key,
            can.bus.set(
                can.bus.SetPayload(path=["adapter", "interface"], value=interface)
            ),
        )
