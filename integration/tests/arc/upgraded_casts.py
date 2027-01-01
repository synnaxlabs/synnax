#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from dataclasses import dataclass

import synnax as sy
from framework.utils import create_virtual_channels
from tests.arc.arc import ArcCase


@dataclass
class Case:
    """A cast of a 0.62 Core, the text that the update writes for it, and its value."""

    name: str
    stored: str
    text: str
    expected: int | float

    @property
    def channel(self) -> str:
        return f"upgraded_cast_{self.name}"

    @property
    def data_type(self) -> sy.DataType:
        if isinstance(self.expected, float):
            return sy.DataType.FLOAT64
        return sy.DataType.INT64

    def source(self, declarations: str, result: str) -> str:
        cast = "f64" if isinstance(self.expected, float) else "i64"
        return (
            f"// {self.stored}\n"
            f"func check_{self.name}() {{\n{declarations}    y := {self.text}\n"
            f"    {self.channel} = {cast}({result})\n}}\n"
            f"start_upgraded_casts_cmd -> check_{self.name}()\n"
        )


NUMBERS = """    rate := 10hz
    slow f64 hz := 2.7hz
    raw series i64 := [3, 4]
"""

# Each cast of a rate kept its number, and a cast to the other sign the integer.
NUMBER_CASES = [
    Case("literal", "i64 ms(10hz)", "i64 ms(i64(10hz))", 10),
    Case("scaled", "i64 ns(5khz)", "i64 ns(i64(5khz))", 5),
    Case("variable", "i64 ms(rate)", "i64 ms(i64(rate))", 10),
    Case("float", "f64 ms(2.5hz)", "f64 ms(f64(2.5hz))", 2.5),
    Case("truncated", "i64 ms(slow)", "i64 ms(i64(slow))", 2),
    Case("narrow", "u8 s(rate)", "u8 s(u8(rate))", 10),
    Case("operator", "i64 ms(rate * 2) + 5ms", "i64 ms(i64(rate * 2)) + 5ms", 25),
    Case("element", "series u64(raw)[1]", "u64(raw[1])", 4),
    Case("operator_element", "series u64(raw * 2)[1]", "u64((raw * 2)[1])", 8),
]

SERIES = """    rates := [10hz, 20hz]
    slows := [2.5hz, 4.5hz]
    raw series i64 := [3, 4]
    spans := [1s, 2s]
"""

# Each cast of a series kept its numbers, but converted the numbers of a literal. The
# value is the one of the second element.
SERIES_CASES = [
    Case(
        "rate_literal",
        "series i64 ms([10hz, 20hz])",
        "[i64 ms(i64(10hz)), i64 ms(i64(20hz))]",
        20,
    ),
    Case("span_literal", "series i64 ms([1s, 2s])", "[i64 ms(1s), i64 ms(2s)]", 2000),
    Case("float_literal", "series f64([1, 2])", "[f64(1), f64(2)]", 2.0),
    Case("rates", "series i64 ms(rates)", "(rates / 1hz * 1ms)", 20),
    Case("float_rates", "series f64 s(slows)", "(slows / 1.0hz * 1.0s)", 4.5),
    Case("spans", "series i64 ms(spans)", "(spans / 1s * 1ms)", 2),
    Case("no_unit", "series i64(spans)", "(spans / 1s)", 2),
    Case("new_unit", "series i64 ms(raw)", "(raw * 1ms)", 4),
    Case("same_type", "series i64(raw * 2)", "(raw * 2)", 8),
    Case("numbers", "series f64([1, 3] / 2)", "([f64(1), f64(3)] / 2)", 1.5),
    Case(
        "numbers_new_unit",
        "series f64 ms([1, 3] / 2)",
        "(([f64(1), f64(3)] / 2) * f64 ms(1))",
        1.5,
    ),
    Case(
        "unit_numbers",
        "series f64 ms([1s, 3s] / 2)",
        "([f64 ms(1s), f64 ms(3s)] / 2)",
        1500.0,
    ),
    Case(
        "unit_product",
        "series i64 ms([1, 2] * 2s + 1s)",
        "([i64(1), i64(2)] * i64 ms(2s) + i64 ms(1s))",
        5000,
    ),
    Case(
        "rate_numbers",
        "series f64 ms([1hz, 3hz] / 2)",
        "([f64 ms(f64(1hz)), f64 ms(f64(3hz))] / 2)",
        1.5,
    ),
]


@dataclass
class SignCase:
    """A cast of a series to the integer of one size with the other sign."""

    source: str
    target: str
    value: str
    expected: int

    @property
    def case(self) -> Case:
        return Case(
            f"{self.source}_to_{self.target}".replace(" ", "_"),
            f"series {self.target}(xs)",
            "cast_out",
            self.expected,
        )

    @property
    def element(self) -> str:
        kind = self.target.split()[0]
        if " " in self.source and " " in self.target:
            return f"{self.target}({kind}(cast_v))"
        return f"{self.target}(cast_v)"

    @property
    def declarations(self) -> str:
        return f"""    xs series {self.source} := [1, {self.value}, 7]
    cast_in := xs
    cast_out := [{self.target}(0), 0, 0][0:len(cast_in)]
    for cast_i, cast_v := cast_in {{
        cast_out[cast_i] = {self.element}
    }}
"""


# Each cast to the other sign read the same bytes.
SIGN_CASES = [
    SignCase("u8", "i8", "201", -55),
    SignCase("i8", "u8", "-4", 252),
    SignCase("u16", "i16", "65531", -5),
    SignCase("i16", "u16", "-4", 65_532),
    SignCase("u32", "i32", "4294967292", -4),
    SignCase("i32", "u32", "-4", 4_294_967_292),
    SignCase("u64", "i64", "9223372036854775807", 9_223_372_036_854_775_807),
    SignCase("i64", "u64", "4", 4),
    SignCase("u8 s", "i8 ms", "201", -55),
]

CASES = [*NUMBER_CASES, *SERIES_CASES, *(sign.case for sign in SIGN_CASES)]


class UpgradedCasts(ArcCase):
    """Check that each text that the update writes for a stored cast has the value that
    the cast had in a 0.62 Core.
    """

    arc_source = """
import time

func check_empty() {
    // series f64([])
    y := [f64(0)][0:0]
    upgraded_cast_empty = len(y)
}
start_upgraded_casts_cmd -> check_empty()
// i64 ms(10hz) as a period: 10 ms, not 100 ms.
func count_kept() {
    upgraded_cast_kept_fires = upgraded_cast_kept_fires + 1
}
time.interval(i64 ms(i64(10hz))) -> count_kept()
func count_rate() {
    upgraded_cast_rate_fires = upgraded_cast_rate_fires + 1
}
time.interval(10hz) -> count_rate()
""" + "".join(
        [
            *(case.source(NUMBERS, "y") for case in NUMBER_CASES),
            *(case.source(SERIES, "y[1]") for case in SERIES_CASES),
            *(sign.case.source(sign.declarations, "y[1]") for sign in SIGN_CASES),
        ]
    )
    arc_name_prefix = "ArcUpgradedCasts"
    start_cmd_channel = "start_upgraded_casts_cmd"
    subscribe_channels = [
        "upgraded_cast_empty",
        "upgraded_cast_kept_fires",
        "upgraded_cast_rate_fires",
        *(case.channel for case in CASES),
    ]

    def setup(self) -> None:
        create_virtual_channels(
            self.client,
            [
                ("upgraded_cast_empty", sy.DataType.INT64),
                ("upgraded_cast_kept_fires", sy.DataType.INT64),
                ("upgraded_cast_rate_fires", sy.DataType.INT64),
                *((case.channel, case.data_type) for case in CASES),
            ],
        )
        super().setup()

    def verify_sequence_execution(self) -> None:
        self.wait_for_eq("upgraded_cast_empty", 0)
        for case in CASES:
            self.log(f"[{case.stored}] Expecting {case.expected}")
            self.wait_for_eq(case.channel, case.expected)
        self.log("Expecting 10 fires at 10 ms for each fire at 10hz")
        self.wait_for_ge("upgraded_cast_rate_fires", 10)
        kept = self.read_tlm("upgraded_cast_kept_fires", 0)
        rate = self.read_tlm("upgraded_cast_rate_fires", 0)
        if kept < 5 * rate:
            self.fail(f"the 10 ms interval fired {kept} times, and 10hz {rate} times")
