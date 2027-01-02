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

ARC_NESTED_SEQUENCE_SOURCE = """
start_nested_sequence_cmd => main()

sequence main() {
    stage idle {
        "idle" -> ns_log
        ns_next => next
    }
    // ──── the last stage completes both sequences ────
    sequence {
        stage {
            "one" -> ns_log
            ns_next => next
        }
        sequence {
            stage {
                "two" -> ns_log
                ns_next => next
            }
            stage {
                "three" -> ns_log
                ns_next => next
            }
        }
    }
    7 -> ns_done
    // ──── one sample moves the inner sequence and ends the stage ────
    stage race {
        "race" -> ns_log
        sequence {
            stage {
                ns_value > 10.0 => next
            }
            stage {
                1 -> ns_inner_started
                ns_value -> ns_inner_seen
            }
        }
        ns_value -> ns_race_seen
        ns_value > 20.0 => next
    }
    // ──── a sequence that completes in a stage does not end it ────
    stage held {
        "held" -> ns_log
        sequence {
            ns_value > 0.0
            1 -> ns_held_inner_done
        }
        ns_value -> ns_held_seen
        ns_next => idle
    }
}
"""

INPUTS = [
    ("ns_next", sy.DataType.UINT8),
    ("ns_value", sy.DataType.FLOAT64),
]
OUTPUTS = [
    ("ns_log", sy.DataType.STRING),
    ("ns_done", sy.DataType.INT64),
    ("ns_inner_started", sy.DataType.UINT8),
    ("ns_inner_seen", sy.DataType.FLOAT64),
    ("ns_race_seen", sy.DataType.FLOAT64),
    ("ns_held_inner_done", sy.DataType.UINT8),
    ("ns_held_seen", sy.DataType.FLOAT64),
]


class NestedSequence(ArcCase):
    """A nested sequence that completes advances its parent sequence, but not a stage
    that holds it. A sample that moves an inner sequence and ends the stage around it
    does both."""

    arc_source = ARC_NESTED_SEQUENCE_SOURCE
    arc_name_prefix = "ArcNestedSequence"
    start_cmd_channel = "start_nested_sequence_cmd"
    subscribe_channels = [name for name, _ in OUTPUTS]

    def setup(self) -> None:
        create_virtual_channels(self.client, INPUTS + OUTPUTS)
        super().setup()

    def _next(self, expected: str) -> None:
        self.writer.write("ns_next", 1)
        self.wait_for_eq("ns_log", expected)

    def _expect_stage(self, expected: str) -> None:
        actual = self.read_tlm("ns_log", "")
        if actual != expected:
            self.fail(f"{actual} runs, expected {expected}")

    def _run_to_race(self) -> None:
        self.wait_for_eq("ns_log", "idle")
        for stage in ("one", "two", "three", "race"):
            self._next(stage)

    def verify_sequence_execution(self) -> None:
        self.log("[Both] One sample moves the inner sequence and ends the stage")
        self._run_to_race()
        self.wait_for_eq("ns_done", 7)
        self.writer.write("ns_value", 25.0)
        self.wait_for_eq("ns_log", "held")
        self.wait_for_eq("ns_race_seen", 25.0)
        self.wait_for_eq("ns_inner_started", 1)

        self.log("[Held] A sequence completes in a stage, and the stage stays")
        self.writer.write("ns_value", 5.0)
        self.wait_for_eq("ns_held_inner_done", 1)
        self.writer.write("ns_value", 6.0)
        self.wait_for_eq("ns_held_seen", 6.0)
        self._expect_stage("held")
        self._next("idle")

        self.log("[Inner] A sample moves only the inner sequence")
        self._run_to_race()
        self.writer.write("ns_value", 15.0)
        self.wait_for_eq("ns_race_seen", 15.0)
        # The inner sequence reads this sample only in its second stage.
        self.writer.write("ns_value", 16.0)
        self.wait_for_eq("ns_inner_seen", 16.0)
        self._expect_stage("race")

        self.log("[Outer] A sample ends the stage and stops the inner sequence")
        self.writer.write("ns_value", 26.0)
        self.wait_for_eq("ns_log", "held")
        self.writer.write("ns_value", 27.0)
        self.wait_for_eq("ns_held_seen", 27.0)
        seen = self.read_tlm("ns_inner_seen")
        if seen != 26.0:
            self.fail(f"the stopped sequence saw {seen}, expected 26 as its last value")
