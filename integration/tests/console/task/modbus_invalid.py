#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Modbus invalid configuration tests through the Console.

The Console form blocks some invalid settings before they reach the Driver and
renders a field error; the rest deploy and the Driver rejects them with an error
status. A bad channel key cannot be entered through the form, and the Core refuses a
zero stream rate on save; both stay with ``driver/modbus_invalid``.
"""

from examples.modbus import ModbusSim

from console.task.modbus import READ_TYPE_NAMES, SERVER_FIELD_LABEL, ModbusRead
from tests.console.task.modbus_case import ModbusCase

REGISTER = READ_TYPE_NAMES["input_register"]
BAD_ADDRESS = 65000


class ModbusInvalidConfig(ModbusCase):
    """Verify invalid Modbus read task configurations are rejected.

    A new task takes the only Modbus server, so a second server leaves it empty.

    Tests (run sequentially on one task page):
        1. No device selected: the form blocks the deploy.
        2. Invalid rates: stream rate above sample rate, the form blocks the deploy.
        3. Invalid address: a register the simulator does not serve, the Driver
           rejects the start.
    """

    def run(self) -> None:
        page = self.test_no_device()
        self.test_invalid_rates(page)
        self.test_invalid_address(page)

    def test_no_device(self) -> ModbusRead:
        self.log("Testing: No device selected")
        second = ModbusSim.create_server(self.client, self.device_rack().key)
        # Selecting the server by name picks the first match, so this name must not
        # contain the simulator's server name.
        second.name = "Modbus Spare Server"
        created = self.client.modbus.servers.create(second, rename_if_taken=True)
        self.track_test_modbus_servers([created.key])
        page = self.create_page(ModbusRead, prefix="Modbus Console Invalid")
        self.assert_device_required(page, label=SERVER_FIELD_LABEL)
        return page

    def test_invalid_rates(self, page: ModbusRead) -> None:
        self.log("Testing: Invalid rates (sample_rate < stream_rate)")
        page.select_server(self.device_name)
        page.add_channel(REGISTER, address=0)
        self.assert_rates_rejected(page)

    def test_invalid_address(self, page: ModbusRead) -> None:
        self.log("Testing: Invalid register address (runtime)")
        self.set_rates(page)
        page.set_address(0, BAD_ADDRESS)
        self.assert_driver_rejects(page, label="invalid address")
