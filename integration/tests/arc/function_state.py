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

ARC_FUNCTION_STATE_SOURCE = """
func tally() {v i64} i64 {
    n i64 $= 0
    n = n + v
    return n
}

// ──── top level ────
fs_x -> tally() -> fs_top_out

// ──── stages ────
start_function_state_cmd => main()

sequence main() {
    stage count {
        "count" -> fs_log
        fs_x -> tally() -> fs_x_out
        fs_y -> tally() -> fs_y_out
        fs_next => other
    }
    stage other {
        "other" -> fs_log
        fs_x -> tally() -> fs_x_out
        fs_next => count
    }
}
"""

INPUTS = [
    ("fs_x", sy.DataType.INT64),
    ("fs_y", sy.DataType.INT64),
    ("fs_next", sy.DataType.UINT8),
]
OUTPUTS = [
    ("fs_top_out", sy.DataType.INT64),
    ("fs_x_out", sy.DataType.INT64),
    ("fs_y_out", sy.DataType.INT64),
    ("fs_log", sy.DataType.STRING),
]


@dataclass
class StateCase:
    label: str
    in_ch: str
    value: int
    expected: dict[str, int | str]


# Consecutive expectations on one output differ, so each wait proves a new write landed.
CASES = [
    StateCase("First", "fs_x", 1, {"fs_x_out": 1, "fs_top_out": 1}),
    StateCase("Kept", "fs_x", 2, {"fs_x_out": 3, "fs_top_out": 3}),
    StateCase("OtherLine", "fs_y", 10, {"fs_y_out": 10}),
    StateCase("StillKept", "fs_x", 3, {"fs_x_out": 6, "fs_top_out": 6}),
    StateCase("Leave", "fs_next", 1, {"fs_log": "other"}),
    StateCase("NextStage", "fs_x", 4, {"fs_x_out": 4, "fs_top_out": 10}),
    StateCase("Return", "fs_next", 1, {"fs_log": "count"}),
    StateCase("Reset", "fs_x", 5, {"fs_x_out": 5, "fs_top_out": 15}),
    StateCase("ResetOtherLine", "fs_y", 20, {"fs_y_out": 20}),
]


class FunctionState(ArcCase):
    """A `$=` variable of a function keeps its value between samples.

    - Each line that calls the function has its own value.
    - The value resets each time the stage that calls the function starts.
    - The value of a call at the top level never resets.
    """

    arc_source = ARC_FUNCTION_STATE_SOURCE
    arc_name_prefix = "ArcFunctionState"
    start_cmd_channel = "start_function_state_cmd"
    subscribe_channels = [name for name, _ in OUTPUTS]

    def setup(self) -> None:
        create_virtual_channels(self.client, INPUTS + OUTPUTS)
        super().setup()

    def verify_sequence_execution(self) -> None:
        self.wait_for_eq("fs_log", "count")
        for case in CASES:
            self.log(f"[{case.label}] Writing {case.value} to {case.in_ch}")
            self.writer.write(case.in_ch, case.value)
            for channel, expected in case.expected.items():
                self.wait_for_eq(channel, expected)
