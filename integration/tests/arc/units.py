#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from tests.arc.arc import ArcCase

ARC_UNITS_SOURCE = """
import math

units_in_psi -> units_flow_bar
units_in_psi * 2.0 -> units_product_bar
units_in_psi -> math.avg(count=1) -> units_average_bar

func body(v f64 psi) {
    units_body_bar = v
    units_body_channel_bar = units_in_psi
}
units_in_psi -> body(v=units_in_psi)

units_in_bar > 50psi -> units_above
"""

PSI = 1 / 14.503773773020923
"""The number of bar in 1 psi."""

OUTPUTS = {
    "units_flow_bar": 1.0,
    "units_product_bar": 2.0,
    "units_average_bar": 1.0,
    "units_body_bar": 1.0,
    "units_body_channel_bar": 1.0,
}
"""Each output in bar, and the factor that the program puts on its input."""


class Units(ArcCase):
    """Test that both runtimes convert between the units of channels.

    Verifies:
    1. A value of a channel in psi reaches a channel in bar in bar, from a flow, a
       product, math.avg(), and the body of a function.
    2. A comparison of a channel in bar with 50 psi changes at 3.447 bar.
    """

    arc_source = ARC_UNITS_SOURCE
    arc_name_prefix = "ArcUnits"
    start_cmd_channel = "start_units_cmd"
    subscribe_channels = [*OUTPUTS, "units_above"]

    def setup(self) -> None:
        units = {"units_in_psi": "psi", "units_in_bar": "bar"}
        units.update(dict.fromkeys(OUTPUTS, "bar"))
        self.client.channels.create(
            [
                sy.Channel(
                    name=name, data_type=sy.DataType.FLOAT64, virtual=True, unit=unit
                )
                for name, unit in units.items()
            ],
            retrieve_if_name_exists=True,
        )
        self.client.channels.create(
            name="units_above",
            data_type=sy.DataType.BOOLEAN,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        super().setup()

    def verify_sequence_execution(self) -> None:
        for psi in (50.0, 120.0):
            self.log(f"Writing {psi} psi")
            self.writer.write("units_in_psi", psi)
            for name, factor in OUTPUTS.items():
                self.wait_for_near(name, psi * factor * PSI, tolerance=1e-9)
        for bar, above in ((3.44, 0), (3.45, 1), (3.44, 0)):
            self.log(f"Writing {bar} bar")
            self.writer.write("units_in_bar", bar)
            self.wait_for_eq("units_above", above)
