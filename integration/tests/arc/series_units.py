#  Copyright 2026 Synnax Labs, Inc.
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
from x import random_name


@dataclass
class Case:
    """One function that writes the i64 or f64 value of expr to its own channel."""

    name: str
    body: str
    expr: str
    expected: int | float

    @property
    def channel(self) -> str:
        return f"series_unit_{self.name}"

    @property
    def data_type(self) -> sy.DataType:
        if isinstance(self.expected, float):
            return sy.DataType.FLOAT64
        return sy.DataType.INT64

    @property
    def source(self) -> str:
        cast = "f64" if isinstance(self.expected, float) else "i64"
        lines = "\n    ".join(
            ["a := [1s, 2s]", "m := [1ms, 2ms]", *self.body.split("\n")]
        )
        return (
            f"func check_{self.name}() {{\n    {lines}\n"
            f"    {self.channel} = {cast}({self.expr})\n}}\n"
            f"start_series_units_cmd -> check_{self.name}()\n"
        )


WRITE_CASES = [
    Case("literal", "s series i64 ms := [1s, 2s]", "s[1]", 2000),
    Case("variable", "s series i64 ms := a", "s[1]", 2000),
    Case("product", "s series i64 ms := a * 2", "s[1]", 4000),
    Case("slice", "s series i64 ms := a[1:]", "s[0]", 2000),
    Case("empty", "b := a[2:]\ns series i64 ms := b", "len(s)", 0),
    Case("stateful", "s series i64 ms $= a", "s[1]", 2000),
    Case("assigned", "m = a", "m[1]", 2000),
    Case("argument", "", "second(a)", 2000),
    Case("returned", "s := made()", "s[1]", 2000),
    Case("copy", "s series i64 ms := a\ns[1] = 7ms", "a[1]", 2),
    Case("truncated", "b := [1500ms, 2999ms]\ns series i64 s := b", "s[1]", 2),
    Case("truncated_neg", "b := [1500ms, -2999ms]\ns series i64 s := b", "s[1]", -2),
]

CALCULATION_CASES = [
    Case("sum", "s := a + m", "s[1]", 2002),
    Case("sum_swapped", "s := m + a", "s[1]", 2002),
    Case("difference", "s := a - m", "s[1]", 1998),
    Case("remainder", "s := a % [300ms, 300ms]", "s[1]", 200),
    Case("quotient", "s := a / [500ms, 500ms]", "s[1]", 4),
    Case("scalar", "s := a + 5ms", "s[1]", 2005),
    Case("scalar_first", "s := 5ms + a", "s[1]", 2005),
    Case("third_unit", "s series i64 us := a + m", "s[1]", 2_002_000),
    Case("scaled_sum", "s := [1psi, 5psi] + 1Pa", "s[1]", 34_474),
    Case("compound", "m += a", "m[1]", 2002),
    Case("compound_scalar", "m += 1s", "m[1]", 1002),
    Case("compound_larger", "a += [1500ms, 1500ms]", "a[1]", 3),
    Case(
        "compare",
        "s := a > [2500ms, 1500ms]\nn := 0\nif s[1] and not s[0] { n = 1 }",
        "n",
        1,
    ),
    Case(
        "compare_scalar",
        "s := a > 1500ms\nn := 0\nif s[1] and not s[0] { n = 1 }",
        "n",
        1,
    ),
    Case(
        "compare_first",
        "s := 1500ms < a\nn := 0\nif s[1] and not s[0] { n = 1 }",
        "n",
        1,
    ),
    Case(
        "compare_equal",
        "s := a == [1000ms, 2001ms]\nn := 0\nif s[0] and not s[1] { n = 1 }",
        "n",
        1,
    ),
]


def compared(
    name: str, kind: str, left: str, op: str, right: str, expected: bool
) -> Case:
    """The number of forms in which left op right holds: two numbers, two series, a
    series and a number, and a number and a series.
    """
    a, a_unit = left.split()
    b, b_unit = right.split()
    return Case(
        name,
        f"p {kind} {a_unit} := {a}\nps series {kind} {a_unit} := [{a}]\n"
        f"q {kind} {b_unit} := {b}\nqs series {kind} {b_unit} := [{b}]\n"
        f"n := 0\nif p {op} q {{ n = n + 1 }}\n"
        f"r1 := ps {op} qs\nif r1[0] {{ n = n + 1 }}\n"
        f"r2 := ps {op} q\nif r2[0] {{ n = n + 1 }}\n"
        f"r3 := p {op} qs\nif r3[0] {{ n = n + 1 }}",
        "n",
        4 if expected else 0,
    )


def calculated(
    name: str, kind: str, left: str, op: str, right: str, expected: int
) -> Case:
    """The value of left op right for two series."""
    a, a_unit = left.split()
    b, b_unit = right.split()
    return Case(
        name,
        f"ps series {kind} {a_unit} := [{a}]\nqs series {kind} {b_unit} := [{b}]\n"
        f"r := ps {op} qs",
        "r[0]",
        expected,
    )


# An operator on two units uses the values before they wrap.
OPERATOR_CASES = [
    compared("gt_i8", "i8", "3 min", ">", "100 s", True),
    compared("lt_i8", "i8", "100 s", "<", "3 min", True),
    compared("ge_i8", "i8", "-3 min", ">=", "-100 s", False),
    compared("le_u8", "u8", "5 min", "<=", "44 s", False),
    compared("eq_i8", "i8", "3 min", "==", "-76 s", False),
    compared("ne_i16", "i16", "3 min", "!=", "2048 ns", True),
    compared("gt_u16", "u16", "3 min", ">", "50000 ms", True),
    compared("gt_i32", "i32", "100000 min", ">", "1705032704 ms", True),
    compared("eq_u32", "u32", "3 min", "==", "3906340864 ns", False),
    compared("gt_i8_psi", "i8", "100 psi", ">", "100 kPa", True),
    compared("gt_i64", "i64", "9223372036854775807 s", ">", "0 ms", True),
    compared(
        "eq_i64", "i64", "9223372036854775 s", "==", "9223372036854775000 ms", True
    ),
    compared(
        "gt_i64_psi",
        "i64",
        "9223372036854775807 psi",
        ">",
        "9223372036854775807 Pa",
        True,
    ),
    compared("gt_u64", "u64", "18446744073709552 s", ">", "384 ms", True),
    compared(
        "gt_u64_psi",
        "u64",
        "18446744073709551615 psi",
        ">",
        "18446744073709551615 Pa",
        True,
    ),
    calculated("div_i8", "i8", "3 min", "/", "2 s", 90),
    calculated("div_i8_larger", "i8", "100 s", "/", "3 min", 0),
    calculated("mod_i8", "i8", "3 min", "%", "100 s", 80),
    calculated("mod_u16", "u16", "3 min", "%", "50000 ms", 30_000),
    calculated("div_i32", "i32", "100000 min", "/", "6000 ms", 1_000_000),
    calculated("add_i8", "i8", "3 min", "+", "1 s", 127),
    calculated("add_i8_fits", "i8", "-100 s", "+", "3 min", 80),
    calculated("sub_u8", "u8", "1 s", "-", "1 min", 0),
    calculated("mul_i32", "i32", "3000000 s", "*", "2 ms", 2_147_483_647),
    calculated(
        "add_i64_fits",
        "i64",
        "-1000 ms",
        "+",
        "9223372036854776 s",
        9_223_372_036_854_775_000,
    ),
    calculated(
        "sub_i64", "i64", "0 ms", "-", "9223372036854776 s", -9_223_372_036_854_775_808
    ),
    calculated("add_i64_psi", "i64", "9223372036854775807 psi", "+", "1 Pa", 2**63 - 1),
    Case(
        "add_compound",
        "ps series i8 s := [100]\nqs series i8 min := [3]\nps += qs",
        "ps[0]",
        127,
    ),
    Case(
        "mod_compound",
        "ps series i8 s := [100]\nqs series i8 min := [3]\nps %= qs",
        "ps[0]",
        100,
    ),
]


def element(
    name: str, kind: str, value: str, units: str, expected: int | float
) -> Case:
    """The value of one element of kind that goes from the first to the second unit."""
    source, target = units.split()
    return Case(
        name,
        f"b series {kind} {source} := [{value}]\ns series {kind} {target} := b",
        "s[0]",
        expected,
    )


# The conversion of each number type: by a whole factor, by a whole divisor, and by a
# factor that is not whole. An element that does not fit stops at the bounds of
# its type.
TYPE_CASES = [
    Case("number_i8_stops", "b i8 min := 3\ns i8 s := b", "s", 127),
    Case("number_i8_stops_neg", "b i8 min := -3\ns i8 s := b", "s", -128),
    Case("number_u32_stops", "b u32 min := 3\ns u32 ns := b", "s", 4_294_967_295),
    Case("number_i8_psi", "b i8 psi := 100\ns i8 kPa := b", "s", 127),
    element("i8_stops", "i8", "3", "min s", 127),
    element("i8_scaled", "i8", "100", "psi kPa", 127),
    element("i8_scaled_neg", "i8", "-100", "psi kPa", -128),
    element("i8_divisor", "i8", "-128", "ms s", 0),
    element("i16_stops", "i16", "3", "min ns", 32_767),
    element("i16_scaled", "i16", "5", "psi Pa", 32_767),
    element("i32_stops", "i32", "3000000", "s ms", 2_147_483_647),
    element("i32_scaled", "i32", "-5", "psi Pa", -34_473),
    element("i32_divisor", "i32", "2147483647", "ns s", 2),
    element("i64_stops", "i64", "-9223372036854775807", "s ms", -(2**63)),
    element("i64_scaled", "i64", "-5", "psi Pa", -34_473),
    element("u8_stops", "u8", "5", "min s", 255),
    element("u8_scaled", "u8", "100", "psi kPa", 255),
    element("u16_factor", "u16", "2", "s ms", 2000),
    element("u16_scaled", "u16", "10", "psi Pa", 65_535),
    element("u32_stops", "u32", "3", "min ns", 4_294_967_295),
    element("u32_scaled", "u32", "5", "psi Pa", 34_473),
    element("u32_divisor", "u32", "4000000000", "um km", 4),
    element("u64_scaled", "u64", "5", "psi Pa", 34_473),
    element("f32_smaller", "f32", "1.5", "s ms", 1500.0),
    element("f32_larger", "f32", "1500.0", "ms s", 1.5000001192092896),
    element("f64_smaller", "f64", "1.5", "s ms", 1500.0),
    element("f64_larger", "f64", "1500.0", "ms s", 1.5),
    element("f64_psi", "f64", "1.0", "psi kPa", 6.894757293168362),
    Case(
        "i64_saturates",
        "b series i64 psi := [9223372036854775807]\ns series i64 Pa := b\nn := 0\n"
        "if i64(s[0]) == 9223372036854775807 { n = 1 }",
        "n",
        1,
    ),
    Case(
        "u64_saturates",
        "b series u64 psi := [18446744073709551615]\ns series u64 Pa := b\nn := 0\n"
        "if u64(s[0]) == 18446744073709551615 { n = 1 }",
        "n",
        1,
    ),
]

CASES = WRITE_CASES + CALCULATION_CASES + OPERATOR_CASES + TYPE_CASES

# The message of the warning for a value that stopped at the bounds of its type.
OVERFLOW_MESSAGE = "A value does not fit in its unit"

# An interval whose period, in seconds, comes from a channel.
PERIOD_CHANNEL = "series_unit_period"
TICK_CHANNEL = "series_unit_tick"
TIMER_SOURCE = f"""
import time
func seconds() i64 s {{
    return i64 s({PERIOD_CHANNEL})
}}
sequence main() {{
    every i64 s := 1s
    stage run {{
        {PERIOD_CHANNEL} -> seconds() -> every
        time.interval(period=every) -> {TICK_CHANNEL}
    }}
}}
1 => main()
"""

CALC_INPUT = "series_unit_calc_input"
CALC_EXPRESSION = f"m := i8 min({CALC_INPUT})\ns i8 s := m\nreturn i64(s)"


class SeriesUnits(ArcCase):
    """Check that a series converts between two units, element by element, in each kind
    of write and calculation, and for each number type. A value that does not fit stops
    at the bounds of its type with a warning, also in a number, in the period of an
    interval, and in a calculated channel.
    """

    arc_source = """
func second(s series i64 ms) i64 {
    return i64(s[1])
}
func made() series i64 ms {
    s := [1s, 2s]
    return s
}
""" + "".join(case.source for case in CASES)
    arc_name_prefix = "ArcSeriesUnits"
    start_cmd_channel = "start_series_units_cmd"
    subscribe_channels = [case.channel for case in CASES]
    collect_task_status = True

    def setup(self) -> None:
        create_virtual_channels(
            self.client,
            [(case.channel, case.data_type) for case in CASES]
            + [
                (PERIOD_CHANNEL, sy.DataType.INT64),
                (TICK_CHANNEL, sy.DataType.UINT8),
                (CALC_INPUT, sy.DataType.INT64),
            ],
        )
        # The run on each rack needs a calculation with its own warning.
        self.calc_output = f"series_unit_calc_{random_name()}"
        self.client.calculations.create(
            name=self.calc_output, expression=CALC_EXPRESSION
        )
        super().setup()
        self.subscribe([TICK_CHANNEL, self.calc_output])

    def verify_sequence_execution(self) -> None:
        for case in CASES:
            self.log(f"[{case.name}] Expecting {case.expected}")
            self.wait_for_eq(case.channel, case.expected)
        self._expect_overflow_warning(self.arc_name)
        self._verify_period()
        self._verify_calculated_channel()

    def _expect_overflow_warning(self, arc: str) -> None:
        key = self.task_key(arc)
        if not self.wait_for_task_status(key, OVERFLOW_MESSAGE):
            self.fail(f"[{arc}] no warning for a value past the bounds of its type")
        if not self.task_is_running(key):
            self.fail(f"[{arc}] the task stopped")

    def _verify_period(self) -> None:
        self.log("[period] Expecting ticks, then a warning for a period past i64 ns")
        arc = self.load_arc(TIMER_SOURCE, name_prefix="ArcUnitPeriod")
        self.wait_for_eq(TICK_CHANNEL, 1)
        self.writer.write(PERIOD_CHANNEL, 2**63 - 1)
        self._expect_overflow_warning(arc)

    def _verify_calculated_channel(self) -> None:
        self.log("[calculated] Expecting 120, then 127 and a warning")
        self.writer.write(CALC_INPUT, 2)
        self.wait_for_eq(self.calc_output, 120)
        self.writer.write(CALC_INPUT, 3)
        self.wait_for_eq(self.calc_output, 127)

        def warned() -> bool | None:
            statuses = self.client.statuses.retrieve(search_term=self.calc_output)
            return (
                any(
                    s.message == OVERFLOW_MESSAGE and self.calc_output in s.description
                    for s in statuses
                )
                or None
            )

        if sy.poll(warned, timeout=5, interval=0.05) is None:
            self.fail("[calculated] no warning for a value past the bounds of i8")
