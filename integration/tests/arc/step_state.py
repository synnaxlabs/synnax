#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from framework.utils import create_virtual_channels
from tests.arc.arc import ArcCase

ARC_STEP_STATE_SOURCE = """
func tally() {v i64} i64 {
    n i64 $= 0
    n = n + v
    return n
}

func reaches_ten() {v i64} bool {
    n i64 $= 0
    n = n + v
    ss_total = n
    return n >= 10
}

start_step_state_cmd => main()

sequence main() {
    stage ready {
        "ready" -> ss_log
        ss_next => next
    }
    "tally" -> ss_log
    ss_x -> tally() -> ss_tally_out
    "gate" -> ss_log
    ss_x -> reaches_ten() => next
    stage done {
        "done" -> ss_log
        ss_next => ready
    }
}
"""

INPUTS = [
    ("ss_x", sy.DataType.INT64),
    ("ss_next", sy.DataType.UINT8),
]
OUTPUTS = [
    ("ss_tally_out", sy.DataType.INT64),
    ("ss_total", sy.DataType.INT64),
    ("ss_log", sy.DataType.STRING),
]


class StepState(ArcCase):
    """A `$=` variable of a function that a step calls keeps its value while the step
    runs, and resets each time the step starts. The sequence does not start again
    between the rounds."""

    arc_source = ARC_STEP_STATE_SOURCE
    arc_name_prefix = "ArcStepState"
    start_cmd_channel = "start_step_state_cmd"
    subscribe_channels = [name for name, _ in OUTPUTS]

    def setup(self) -> None:
        create_virtual_channels(self.client, INPUTS + OUTPUTS)
        super().setup()

    def _round(self, tallied: int, gated: list[tuple[int, int]]) -> None:
        """Run the steps once. Each sample of gated comes with the total that the gate
        then holds. A gate that opens before the last sample never gives its total."""
        self.wait_for_eq("ss_log", "ready")
        self.writer.write("ss_next", 1)
        self.wait_for_eq("ss_log", "tally")
        self.writer.write("ss_x", tallied)
        self.wait_for_eq("ss_tally_out", tallied)
        self.wait_for_eq("ss_log", "gate")
        for value, total in gated:
            self.writer.write("ss_x", value)
            self.wait_for_eq("ss_total", total)
        self.wait_for_eq("ss_log", "done")

    def verify_sequence_execution(self) -> None:
        self.log("[First] The gate adds up the samples of its step")
        self._round(5, [(4, 4), (3, 7), (6, 13)])
        self.writer.write("ss_next", 1)
        self.log("[Again] Both steps start from zero")
        self._round(8, [(2, 2), (7, 9), (1, 10)])
