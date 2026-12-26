#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import override

from framework.test_case import TestCase


class SerialListPorts(TestCase):
    """Asks a Driver for the serial ports of its host. The host may have none, so this
    checks only that the Driver answers with a list."""

    @override
    def run(self) -> None:
        rack = self.client.racks.retrieve(name=self.options.driver_rack)
        ports = self.client.serial.list_ports(rack.key)
        self.log(f"The Driver found {len(ports)} serial ports: {ports}")
