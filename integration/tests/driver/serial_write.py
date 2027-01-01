#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import sys

from examples.serial_sim import SerialSim

import synnax as sy
from synnax import serial
from tests.driver.bus_task import BusWriteCase


class SerialWrite(BusWriteCase[serial.WriteTask]):
    """Sends a setpoint line to the serial simulator for each command."""

    sim_classes = [SerialSim]
    task_name = "Serial Write"
    channel_prefix = "serial"

    def setup(self) -> None:
        if sys.platform == "win32":
            self.skip("Pseudo-terminals need POSIX")
        super().setup()

    def task(self, *, name: str, targets: list[sy.bus.WriteTarget]) -> serial.WriteTask:
        return serial.WriteTask(
            name=name,
            device=self.client.serial.ports.retrieve(name=self.device_name).key,
            targets=targets,
        )

    def received(self) -> list[str]:
        return SerialSim.received()
