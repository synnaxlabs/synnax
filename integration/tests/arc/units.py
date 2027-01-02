#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from framework.utils import hold
from tests.arc.arc import ArcCase

ARC_UNITS_SOURCE = """
import math

func pace() f64 km/h {
    return 36km / 2h
}
units_in_psi -> pace() -> units_pace

units_in_psi -> units_flow_bar
units_in_psi * 2.0 -> units_product_bar
units_in_psi -> math.avg(count=1) -> units_average_bar
units_rising -> math.derivative() -> units_rate
units_rising -> math.derivative() -> units_rate_min
units_in_psi -> 3.0psi / 2.0psi -> units_ratio_bar

limit := 50.0
limit -> units_limit_psi
limit -> units_limit_bar

units_distance / 2h -> units_speed
units_volts * units_amps -> units_power
math.abs(-2km) / units_time -> units_call_speed
math.abs(-2) * units_amps -> units_call_amps
2.5 / 4mV * units_volts -> units_cancelled

units_temp -> units_temp_f
(f64 degF(units_temp) + 50degF) / 2 -> units_mean_f

func body(v f64 psi) {
    units_body_bar = v
    units_body_channel_bar = units_in_psi
    half := v
    half *= 50pct
    units_half_bar = half
}
units_in_psi -> body(v=units_in_psi)

units_in_bar > 50psi -> units_above
"""

ARC_KEPT_UNITS_SOURCE = """
units_kept_in > 50 -> units_kept_above
units_kept_count > 1500 -> units_kept_count_above

func hold(v f64) {
    units_kept_out = 50.0
}
units_kept_start -> hold(v=units_kept_start)
"""

KEPT = {
    "units_kept_in": (sy.DataType.FLOAT64, "psi", "bar"),
    "units_kept_out": (sy.DataType.FLOAT64, "psi", "bar"),
    "units_kept_count": (sy.DataType.INT32, "Pa", "kPa"),
}
"""The type of each channel that moves, the unit that the program keeps, and the new
unit of the channel."""

PSI = 1 / 14.503773773020923
"""The number of bar in 1 psi."""

OUTPUTS = {
    "units_flow_bar": 1.0,
    "units_product_bar": 2.0,
    "units_average_bar": 1.0,
    "units_body_bar": 1.0,
    "units_body_channel_bar": 1.0,
    "units_half_bar": 0.5,
}
"""Each output in bar, and the factor that the program puts on its input."""

NUMBERS = {
    "units_ratio_bar": ("bar", 1.5),
    "units_limit_psi": ("psi", 50.0),
    "units_limit_bar": ("bar", 50.0),
}
"""The unit of each output that takes a number with no unit, and that number."""

FACTORS = {
    "units_distance": ("km", 10.0),
    "units_volts": ("V", 200.0),
    "units_amps": ("A", 5.0),
    "units_time": ("s", 4.0),
    "units_temp": ("degC", 25.0),
}
"""The unit of each input of the math, and the number to write."""

RESULTS = {
    "units_speed": ("m/s", 10_000 / 7200),
    "units_power": ("kW", 1.0),
    "units_call_speed": ("m/s", 500.0),
    "units_call_amps": ("A", 10.0),
    "units_cancelled": ("%", 125_000.0),
    "units_temp_f": ("degF", 77.0),
    "units_mean_f": ("degF", 63.5),
}
"""The unit of each output that takes the math, and its number."""


class Units(ArcCase):
    """Test that both runtimes convert between the units of channels.

    Verifies:
    1. A value of a channel in psi reaches a channel in bar in bar, from a flow, a
       product, math.avg(), and the body of a function. The result of a function in
       km/h reaches a channel in m/s in m/s.
    2. A number with no unit, which is a ratio of two literals or a variable, reaches
       a channel in any unit as it is.
    3. A comparison of a channel in bar with 50 psi changes at 3.447 bar.
    4. A distance in km over a time in h reaches a channel in m/s, and V times A reaches
       a channel in kW. Units that cancel, V over mV, give a plain number, which reaches
       a channel in % as it is.
    5. A whole number in a call keeps its own unit: 2 km over a time in s reaches a
       channel in m/s. With no unit, it leaves the unit of the other factor as it is.
    6. The derivative of a channel in psi reaches a channel in psi/min as 60 times the
       number that reaches a channel in psi/s.
    7. A reading in °C reaches a channel in °F in °F, and a mean of two readings in °F
       does too.
    8. A program keeps the unit of a channel that moves to another one: its plain
       numbers stay in the old unit in a comparison, in a write, and for a channel of
       whole numbers.
    """

    arc_source = ARC_UNITS_SOURCE
    arc_name_prefix = "ArcUnits"
    start_cmd_channel = "start_units_cmd"
    subscribe_channels = [
        *OUTPUTS,
        *NUMBERS,
        *RESULTS,
        "units_above",
        "units_pace",
        "units_rate",
        "units_rate_min",
        "units_kept_out",
        "units_kept_above",
        "units_kept_count_above",
    ]

    def setup(self) -> None:
        units = {
            "units_in_psi": "psi",
            "units_in_bar": "bar",
            "units_pace": "m/s",
            "units_rising": "psi",
            "units_rate": "psi/s",
            "units_rate_min": "psi/min",
        }
        units.update(dict.fromkeys(OUTPUTS, "bar"))
        for channels in (NUMBERS, FACTORS, RESULTS):
            units.update({name: unit for name, (unit, _) in channels.items()})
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
            [
                sy.Channel(name=name, data_type=sy.DataType.BOOLEAN, virtual=True)
                for name in (
                    "units_above",
                    "units_kept_above",
                    "units_kept_count_above",
                )
            ],
            retrieve_if_name_exists=True,
        )
        self.client.channels.create(
            name="units_kept_start",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        self.kept = [
            self.move(name, data_type, old, new)
            for name, (data_type, old, new) in KEPT.items()
        ]
        super().setup()

    def move(
        self, name: str, data_type: sy.DataType, old: str, new: str
    ) -> sy.channel.UnitUse:
        """Create a channel whose oldest samples are in old and whose new ones are in
        new, and return its use in old."""
        ch = self.client.channels.create(
            name=name, data_type=data_type, virtual=True, retrieve_if_name_exists=True
        )
        self.client.channels.dispatch(
            ch.key,
            [
                sy.channel.set_unit(sy.channel.SetUnitPayload(unit=new)),
                sy.channel.label_unit(sy.channel.LabelUnitPayload(key=0, unit=old)),
            ],
        )
        return sy.channel.UnitUse(channel=ch.key, unit=0)

    def verify_sequence_execution(self) -> None:
        for psi in (50.0, 120.0):
            self.log(f"Writing {psi} psi")
            self.writer.write("units_in_psi", psi)
            for name, factor in OUTPUTS.items():
                self.wait_for_near(name, psi * factor * PSI, tolerance=1e-9)
        for name, (_, number) in FACTORS.items():
            self.log(f"Writing {number} to {name}")
            self.writer.write(name, number)
        for name, (_, number) in (NUMBERS | RESULTS).items():
            self.wait_for_near(name, number, tolerance=1e-9)
        for bar, above in ((3.44, 0), (3.45, 1), (3.44, 0)):
            self.log(f"Writing {bar} bar")
            self.writer.write("units_in_bar", bar)
            self.wait_for_eq("units_above", above)
        self.wait_for_near("units_pace", 5.0, tolerance=1e-9)
        self.log("Raising a pressure by 1 psi")
        self.writer.write("units_rising", 0.0)
        hold(0.2, reason="gives the two samples different times")
        self.writer.write("units_rising", 1.0)
        self.wait_for_gt("units_rate", 0.0)
        per_second = self.read_tlm("units_rate", 0.0)
        self.wait_for_near("units_rate_min", 60 * per_second, tolerance=1e-6)

        self.load_arc(
            ARC_KEPT_UNITS_SOURCE, name_prefix="ArcKeptUnits", units=self.kept
        )
        for bar, above in ((3.44, 0), (3.45, 1), (3.44, 0)):
            self.log(f"Writing {bar} bar to a program that keeps psi")
            self.writer.write("units_kept_in", bar)
            self.wait_for_eq("units_kept_above", above)
        for kpa, above in ((1, 0), (2, 1), (1, 0)):
            self.log(f"Writing {kpa} kPa to a program that keeps Pa")
            self.writer.write("units_kept_count", kpa)
            self.wait_for_eq("units_kept_count_above", above)
        self.log("Writing 50 psi from a program that keeps psi")
        self.writer.write("units_kept_start", 1.0)
        self.wait_for_near("units_kept_out", 50 * PSI, tolerance=1e-9)
