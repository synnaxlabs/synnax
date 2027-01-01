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

INTEGERS = {
    "i8": sy.DataType.INT8,
    "i16": sy.DataType.INT16,
    "i32": sy.DataType.INT32,
    "i64": sy.DataType.INT64,
}
FLOATS = {"f32": sy.DataType.FLOAT32, "f64": sy.DataType.FLOAT64}


def _integer_source(t: str) -> str:
    # Each result widens to i64, because a narrow value can hold bits past its width.
    return f"""
func edges_{t}() {{x {t}}} str {{
    minus {t} := -1
    two {t} := 2
    s := [x, x]
    quotients := s / minus
    remainders := s % minus
    negated := -s
    r := str(i64(x % minus))
    r = r + ";" + str(i64(x / two))
    r = r + ";" + str(i64(x % two))
    r = r + ";" + str(i64(x ^ minus))
    r = r + ";" + str(i64(x ^ two))
    r = r + ";" + str(i64(quotients[1]))
    r = r + ";" + str(i64(remainders[1]))
    r = r + ";" + str(i64(negated[1]))
    r = r + ";" + str(i64(-x))
    return r
}}
ne_{t}_in -> edges_{t}() -> ne_{t}_out
"""


def _float_source(t: str) -> str:
    return f"""
func edges_{t}() {{x {t}}} str {{
    two {t} := 2.0
    minus_two {t} := -2.0
    zero {t} := 0.0
    s := [x, x]
    remainders := s % two
    r := str(x % two)
    r = r + ";" + str(x % minus_two)
    r = r + ";" + str(x % zero)
    r = r + ";" + str(x / zero)
    r = r + ";" + str(remainders[1])
    return r
}}
ne_{t}_in -> edges_{t}() -> ne_{t}_out
"""


@dataclass
class EdgeCase:
    label: str
    type: str
    value: float
    # The results of the function, in line order.
    expected: list[str]


def _integer_cases(t: str) -> list[EdgeCase]:
    minimum = -(2 ** (int(t[1:]) - 1))
    low, half = str(minimum), str(minimum // 2)
    return [
        EdgeCase("Minimum", t, minimum, ["0", half, "0", "0", "0", low, "0", low, low]),
        EdgeCase("Negative", t, -7, ["0", "-3", "-1", "0", "49", "7", "0", "7", "7"]),
        EdgeCase("MinusOne", t, -1, ["0", "0", "-1", "-1", "1", "1", "0", "1", "1"]),
        EdgeCase("Zero", t, 0, ["0", "0", "0", "0", "0", "0", "0", "0", "0"]),
        EdgeCase("Positive", t, 7, ["0", "3", "1", "0", "49", "-7", "0", "-7", "-7"]),
    ]


def _float_cases(t: str) -> list[EdgeCase]:
    return [
        EdgeCase("Negative", t, -7.5, ["-1.5", "-1.5", "NaN", "-Infinity", "-1.5"]),
        EdgeCase("Zero", t, 0, ["0", "0", "NaN", "NaN", "0"]),
        EdgeCase("Positive", t, 7.5, ["1.5", "1.5", "NaN", "Infinity", "1.5"]),
    ]


CASES = [c for t in INTEGERS for c in _integer_cases(t)] + [
    c for t in FLOATS for c in _float_cases(t)
]


class NumberEdges(ArcCase):
    """Division, remainder, power and negation at the edges of each signed type.

    - An integer division truncates toward zero, and `%` has the sign of its left side.
    - A negative power of an integer truncates toward zero, and an overflow wraps.
    - A negation wraps, for one value and for a series. A series division also wraps.
    - A float `%` by zero is NaN, and a float division by zero is NaN or infinity.
    """

    arc_source = "".join(_integer_source(t) for t in INTEGERS) + "".join(
        _float_source(t) for t in FLOATS
    )
    arc_name_prefix = "ArcNumberEdges"
    start_cmd_channel = "start_number_edges_cmd"
    subscribe_channels = [f"ne_{t}_out" for t in [*INTEGERS, *FLOATS]]

    def setup(self) -> None:
        types = {**INTEGERS, **FLOATS}
        create_virtual_channels(
            self.client,
            [(f"ne_{t}_in", data_type) for t, data_type in types.items()]
            + [(f"ne_{t}_out", sy.DataType.STRING) for t in types],
        )
        super().setup()

    def verify_sequence_execution(self) -> None:
        for case in CASES:
            self.log(f"[{case.label}] Writing {case.value} to ne_{case.type}_in")
            self.writer.write(f"ne_{case.type}_in", case.value)
            self.wait_for_eq(f"ne_{case.type}_out", ";".join(case.expected))
