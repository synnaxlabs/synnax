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

# The upgrade writes these forms for a stored line that is only a value. Each function
# counts or repeats its runs on a channel, so a missed or an extra run shows.
ARC_LONE_VALUE_SOURCE = """
func count_start() f64 {
    n i64 $= 0
    n = n + 1
    lone_start_runs = n
    return 1.0
}

func count_sample() f64 {
    n i64 $= 0
    n = n + 1
    lone_sample_runs = n
    return 1.0
}

func mark(v f64) f64 {
    lone_body_seen = v
    return 1.0
}

func keep() {v f64} {
    unused := mark(v) * 2.0
}

func unused_value() {v f64} {}

sequence main() {
    stage run {
        count_start() + 1.0 -> unused_value()
        count_sample() * lone_pt -> unused_value()
        lone_body_in -> keep()
        1 -> lone_entered
    }
}

start_lone_value_cmd => main()
"""

OUTPUTS = ["lone_start_runs", "lone_sample_runs", "lone_body_seen", "lone_entered"]


class LoneValue(ArcCase):
    """Test the text that the upgrade writes for a line that is only a value.

    In a stage, a value that names no channel runs one time when the stage starts, and a
    value that names a channel runs when that channel gets new samples. In a function, a
    value in a variable runs each time that the function runs.
    """

    arc_source = ARC_LONE_VALUE_SOURCE
    arc_name_prefix = "ArcLoneValue"
    start_cmd_channel = "start_lone_value_cmd"
    subscribe_channels = OUTPUTS

    def setup(self) -> None:
        create_virtual_channels(
            self.client,
            [
                ("lone_pt", sy.DataType.FLOAT64),
                ("lone_body_in", sy.DataType.FLOAT64),
                ("lone_body_seen", sy.DataType.FLOAT64),
                ("lone_start_runs", sy.DataType.INT64),
                ("lone_sample_runs", sy.DataType.INT64),
                ("lone_entered", sy.DataType.UINT8),
            ],
        )
        super().setup()

    def _verify_stage_start(self) -> None:
        self.log("[start] A value that names no channel runs when the stage starts")
        self.wait_for_eq("lone_entered", 1)
        self.wait_for_eq("lone_start_runs", 1)

    def _verify_samples(self) -> None:
        self.log("[sample] A value that names a channel runs on each write of it")
        for run in range(1, 5):
            self.writer.write("lone_pt", 10.0 * run)
            self.wait_for_eq("lone_sample_runs", run)

    def _verify_body(self) -> None:
        self.log("[body] A value in a variable of a function runs with the function")
        for value in (2.5, 3.5, 4.5):
            self.writer.write("lone_body_in", value)
            self.wait_for_eq("lone_body_seen", value)

    def _verify_no_extra_runs(self) -> None:
        """The cycles of the other flows must not run a value of the stage again.

        The next sample gives the next count only when no cycle between them ran the
        value, and the count of the start arrives on the same stream before it.
        """
        self.log("[extra] The other flows run no value of the stage again")
        self.writer.write("lone_pt", 50.0)
        self.wait_for_eq("lone_sample_runs", 5)
        runs = self.read_tlm("lone_start_runs")
        if runs != 1:
            self.fail(f"lone_start_runs is {runs}, expected 1")

    def verify_sequence_execution(self) -> None:
        self._verify_stage_start()
        self._verify_samples()
        self._verify_body()
        self._verify_no_extra_runs()
