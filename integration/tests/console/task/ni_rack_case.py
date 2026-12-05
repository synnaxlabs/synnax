#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import synnax as sy
from console.case import ConsoleCase
from framework.hardware_case import HardwareCase


class NIRackCase(HardwareCase, ConsoleCase):
    """ConsoleCase with a helper to create the NI test rack the form tests share."""

    def create_test_ni_rack(self, rack_name: str, *, device_name: str) -> None:
        """Create a rack holding one NI 9229 module, both deleted in teardown. The
        module has an identifier, so no configure form renames it on the first
        channel, and later channels still find it by name."""
        rack = self.create_test_rack(rack_name)
        self.create_test_ni_devices(
            [
                sy.ni.device.Device(
                    rack=rack.key,
                    name=device_name,
                    model="NI 9229",
                    resource_name=str(uuid4()),
                    alias=device_name,
                    identifier=f"{device_name}Mod1",
                )
            ]
        )
