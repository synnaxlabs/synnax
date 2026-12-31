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
    return n >= 10
}

ss_x -> ss_seen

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
    ("ss_seen", sy.DataType.INT64),
    ("ss_tally_out", sy.DataType.INT64),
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

    def _round(self, tallied: int, below: list[int], last: int) -> None:
        """Run the steps once. The values of below keep the gate closed, and last
        opens it."""
        self.wait_for_eq("ss_log", "ready")
        self.writer.write("ss_next", 1)
        self.wait_for_eq("ss_log", "tally")
        self.writer.write("ss_x", tallied)
        self.wait_for_eq("ss_tally_out", tallied)
        self.wait_for_eq("ss_log", "gate")
        for value in below:
            self.writer.write("ss_x", value)
            self.wait_for_eq("ss_seen", value)
            actual = self.read_tlm("ss_log", "")
            if actual != "gate":
                self.fail(f"the gate opened at {value}, and {actual} runs")
        self.writer.write("ss_x", last)
        self.wait_for_eq("ss_log", "done")

    def verify_sequence_execution(self) -> None:
        self.log("[First] The gate adds up the samples of its step")
        self._round(5, below=[4, 3], last=6)
        self.writer.write("ss_next", 1)
        self.log("[Again] Both steps start from zero")
        self._round(8, below=[2, 7], last=1)
