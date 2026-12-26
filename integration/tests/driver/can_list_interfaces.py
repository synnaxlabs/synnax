#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import override

from examples.can_sim import CANSim

from framework.test_case import TestCase
from synnax import can


class CANListInterfaces(TestCase):
    """Lists the CAN interfaces that a Driver finds, with a virtual one on its host."""

    @override
    def setup(self) -> None:
        if not CANSim.available():
            self.skip(f"{CANSim.interface} is missing or down on this host")

    @override
    def run(self) -> None:
        rack = self.client.racks.retrieve(name=self.options.driver_rack)
        listing = self.client.can.list_interfaces(rack.key)
        adapter = can.bus.SocketcanAdapter(interface=CANSim.interface)
        assert can.Interface(adapter=adapter) in listing.interfaces, listing
