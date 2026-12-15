#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
import sys

from examples.modbus import ModbusSerialSim

import synnax as sy
from tests.console.device.connect_network import NETWORK
from tests.console.task.modbus_case import ModbusCase
from x import random_name


class ConnectSerial(ModbusCase):
    """Connect a unit on a serial line through the connect form. The Driver checks the
    port and the unit before the Console saves the server. The line is a
    pseudo-terminal, so the case runs only on POSIX."""

    sim_classes = [ModbusSerialSim]

    def setup(self) -> None:
        if sys.platform == "win32":
            self.skip("Pseudo-terminals need POSIX")
        super().setup()

    def run(self) -> None:
        devices = self.console.devices
        devices.open_connect()
        devices.pick_integration(NETWORK)
        devices.modal.get_by_role("button", name="Serial", exact=True).click()
        name = f"Serial unit {random_name()}"
        self.test_missing_port(name)
        self.test_connect_unit(name)

    def test_missing_port(self, name: str) -> None:
        """A port that does not exist blocks the connection."""
        self.log("Testing: Connect a missing serial port")
        devices = self.console.devices
        devices.fill_connect_serial(name=name, serial_port="/dev/synnax-missing-port")
        self.assert_connect_failed(name)

    def test_connect_unit(self, name: str) -> None:
        """Unit 2 answers on the line, and the server keeps the line settings."""
        self.log("Testing: Connect unit 2 on the serial line")
        devices = self.console.devices
        layout = self.console.layout
        layout.click_btn("Parity")
        layout.select_from_dropdown("None", exact=True)
        devices.modal.get_by_label(re.compile(r"^Unit ID\b")).fill("2")
        devices.fill_connect_serial(name=name, serial_port=ModbusSerialSim.serial_port)
        devices.modal.wait_for(state="hidden", timeout=15000)
        server = self.client.modbus.servers.retrieve(name=name)
        self.track_test_modbus_servers([server.key])
        expected = sy.modbus.server.RtuConnection(
            serial_port=ModbusSerialSim.serial_port,
            unit_id=2,
            baud_rate=sy.modbus.server.BaudRate.b19200,
            parity=sy.modbus.server.PARITY_NONE,
            stop_bits=sy.modbus.server.StopBits.one,
        )
        stored = server.connection
        assert isinstance(stored, sy.modbus.server.RtuConnection), stored
        fields = {"serial_port", "unit_id", "baud_rate", "parity", "stop_bits"}
        assert stored.model_dump(include=fields) == expected.model_dump(
            include=fields
        ), f"'{name}' should store {expected}, got {stored}"
