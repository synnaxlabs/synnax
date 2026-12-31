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

ARC_NOT_FINITE_SOURCE = """
import math

func flag(b bool) str {
    if b {
        return "1"
    }
    return "0"
}

// ──── each comparison and check ────
func check_f64() {x f64} str {
    r := flag(x < 15.0) + flag(x <= 15.0) + flag(x > 15.0) + flag(x >= 15.0)
    r = r + flag(x == 15.0) + flag(x != 15.0) + flag(x == x) + flag(x != x)
    r = r + flag(math.is_nan(x)) + flag(math.is_infinite(x))
    return r + flag(math.is_finite(x))
}

func check_f32() {x f32} str {
    r := flag(x < 15.0) + flag(x <= 15.0) + flag(x > 15.0) + flag(x >= 15.0)
    r = r + flag(x == 15.0) + flag(x != 15.0) + flag(x == x) + flag(x != x)
    r = r + flag(math.is_nan(x)) + flag(math.is_infinite(x))
    return r + flag(math.is_finite(x))
}

nf_f64 -> check_f64() -> nf_f64_out
nf_f32 -> check_f32() -> nf_f32_out

// ──── transitions ────
start_not_finite_cmd => main()

sequence main() {
    stage run {
        "run" -> nf_log
        nf_speed -> nf_speed_seen
        nf_speed < 15.0 => slow
        not math.is_finite(nf_speed) => lost
    }
    stage slow {
        "slow" -> nf_log
        nf_next => run
    }
    stage lost {
        "lost" -> nf_log
        nf_next => run
    }
}
"""

INPUTS = [
    ("nf_f64", sy.DataType.FLOAT64),
    ("nf_f32", sy.DataType.FLOAT32),
    ("nf_speed", sy.DataType.FLOAT64),
    ("nf_next", sy.DataType.UINT8),
]
OUTPUTS = [
    ("nf_f64_out", sy.DataType.STRING),
    ("nf_f32_out", sy.DataType.STRING),
    ("nf_speed_seen", sy.DataType.FLOAT64),
    ("nf_log", sy.DataType.STRING),
]

NAN, INF = float("nan"), float("inf")


@dataclass
class CheckCase:
    label: str
    value: float
    # The results of <, <=, >, >=, ==, !=, x == x, x != x, is_nan, is_infinite, and
    # is_finite.
    expected: str


CHECK_CASES = [
    CheckCase("NaN", NAN, "00000101100"),
    CheckCase("Infinity", INF, "00110110010"),
    CheckCase("Equal", 15, "01011010001"),
    CheckCase("NegativeInfinity", -INF, "11000110010"),
    CheckCase("Finite", 1, "11000110001"),
]


@dataclass
class SpeedCase:
    label: str
    value: float
    expected: str


SPEED_CASES = [
    SpeedCase("Slow", 10, "slow"),
    SpeedCase("NaN", NAN, "lost"),
    SpeedCase("Infinity", INF, "lost"),
    # Both transitions are true, and the first in line order acts.
    SpeedCase("NegativeInfinity", -INF, "slow"),
]


class NotFinite(ArcCase):
    """NaN and infinity in comparisons, in the `math` checks, and in transitions.

    NaN fails each comparison except `!=`, so a limit on a NaN speed never acts and a
    stage needs `math.is_finite` to leave.
    """

    arc_source = ARC_NOT_FINITE_SOURCE
    arc_name_prefix = "ArcNotFinite"
    start_cmd_channel = "start_not_finite_cmd"
    subscribe_channels = [name for name, _ in OUTPUTS]

    def setup(self) -> None:
        create_virtual_channels(self.client, INPUTS + OUTPUTS)
        super().setup()

    def _verify_checks(self) -> None:
        for t in ("f64", "f32"):
            for case in CHECK_CASES:
                self.log(f"[{case.label}] Writing {case.value} to nf_{t}")
                self.writer.write(f"nf_{t}", case.value)
                self.wait_for_eq(f"nf_{t}_out", case.expected)

    def _verify_transitions(self) -> None:
        self.wait_for_eq("nf_log", "run")
        # Only the run stage gives nf_speed_seen, so it gives 21 only if 20 did not end it.
        for speed in (20, 21):
            self.log(f"[Fast] Writing {speed}: the stage must keep running")
            self.writer.write("nf_speed", speed)
            self.wait_for_eq("nf_speed_seen", speed)
        for case in SPEED_CASES:
            self.log(f"[{case.label}] Writing {case.value} to nf_speed")
            self.writer.write("nf_speed", case.value)
            self.wait_for_eq("nf_log", case.expected)
            self.writer.write("nf_next", 1)
            self.wait_for_eq("nf_log", "run")

    def verify_sequence_execution(self) -> None:
        self._verify_checks()
        self._verify_transitions()
