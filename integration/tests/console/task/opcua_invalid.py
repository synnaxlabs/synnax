#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""OPC UA invalid configuration tests through the Console.

The Console form blocks some invalid settings before they reach the Driver and
renders a field error; the rest deploy and the Driver rejects them with an error
status. The driver-side cases that need a hand-edited config (bad channel key, bad
node ID) cannot be reached through the form and stay with ``driver/opcua_invalid``.
"""

from console.task.opcua import OPCUARead
from tests.console.task.opcua_case import FLOAT_NODES, OPCUACase

NODE = next(iter(FLOAT_NODES))


class OPCUAInvalidConfig(OPCUACase):
    """Verify invalid OPC UA read task configurations are rejected.

    A new task takes the simulator's server, the only OPC UA device, so a missing
    device cannot be reached here. ``modbus_invalid`` covers it.

    Tests (run sequentially on one task page):
        1. Invalid rates: stream rate above sample rate, the form blocks the deploy.
        2. No enabled channels: the form blocks the deploy.
    """

    def run(self) -> None:
        page = self.create_page(OPCUARead, prefix="OPCUA Console Invalid")
        self.test_invalid_rates(page)
        self.test_no_enabled_channels(page)

    def test_invalid_rates(self, page: OPCUARead) -> None:
        self.log("Testing: Invalid rates (sample_rate < stream_rate)")
        self.select_server(page)
        page.add_channels([NODE])
        self.assert_rates_rejected(page)

    def test_no_enabled_channels(self, page: OPCUARead) -> None:
        self.log("Testing: No enabled channels")
        self.set_rates(page)
        page.disable_channel(NODE)
        self.assert_channel_required(page)
