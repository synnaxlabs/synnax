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

ARC_TRANSITION_ORDER_SOURCE = """
start_transition_order_cmd => main()

sequence main() {
    // ──── the narrow condition first ────
    stage narrow_first {
        "narrow_first" -> to_log
        to_in -> to_before
        to_in > 20.0 => high
        to_in > 10.0 => middle
        to_in > 0.0 => low
        to_in -> to_after
        to_next => wide_first
    }
    // ──── the wide condition first ────
    stage wide_first {
        "wide_first" -> to_log
        to_in -> to_before
        to_in > 0.0 => low
        to_in > 10.0 => middle
        to_in > 20.0 => high
        to_in -> to_after
    }
    stage high {
        "high" -> to_log
        to_next => narrow_first
    }
    stage middle {
        "middle" -> to_log
        to_next => narrow_first
    }
    stage low {
        "low" -> to_log
        to_next => narrow_first
    }
}
"""

INPUTS = [
    ("to_in", sy.DataType.FLOAT64),
    ("to_next", sy.DataType.UINT8),
]
OUTPUTS = [
    ("to_log", sy.DataType.STRING),
    ("to_before", sy.DataType.FLOAT64),
    ("to_after", sy.DataType.FLOAT64),
]


@dataclass
class OrderCase:
    label: str
    # The stage that gets value.
    start: str
    value: float
    # The stage that value starts, or None when start must keep running.
    expected: str | None


CASES = [
    OrderCase("AllTrue", "narrow_first", 25, "high"),
    OrderCase("TwoTrue", "narrow_first", 15, "middle"),
    OrderCase("OneTrue", "narrow_first", 5, "low"),
    OrderCase("NoneTrue", "narrow_first", -1, None),
    OrderCase("AllTrueWideFirst", "wide_first", 26, "low"),
    OrderCase("NoneTrueWideFirst", "wide_first", -2, None),
    OrderCase("TwoTrueWideFirst", "wide_first", 16, "low"),
]


class TransitionOrder(ArcCase):
    """When one sample makes several transitions of a stage true, the first in line
    order acts. The lines before and after the transitions still write that sample."""

    arc_source = ARC_TRANSITION_ORDER_SOURCE
    arc_name_prefix = "ArcTransitionOrder"
    start_cmd_channel = "start_transition_order_cmd"
    subscribe_channels = [name for name, _ in OUTPUTS]

    def setup(self) -> None:
        create_virtual_channels(self.client, INPUTS + OUTPUTS)
        super().setup()

    def _go_to(self, current: str, target: str) -> str:
        """Move the sequence from current to target, and return target."""
        if current not in ("narrow_first", "wide_first"):
            self.writer.write("to_next", 1)
            current = "narrow_first"
            self.wait_for_eq("to_log", current)
        if current != target:
            self.writer.write("to_next", 1)
            self.wait_for_eq("to_log", target)
        return target

    def verify_sequence_execution(self) -> None:
        current = "narrow_first"
        self.wait_for_eq("to_log", current)
        for case in CASES:
            current = self._go_to(current, case.start)
            self.log(f"[{case.label}] Writing {case.value} in {case.start}")
            self.writer.write("to_in", case.value)
            if case.expected is not None:
                current = case.expected
                self.wait_for_eq("to_log", current)
            # Each value is new, so each wait proves that this sample landed.
            self.wait_for_eq("to_before", case.value)
            self.wait_for_eq("to_after", case.value)
            actual = self.read_tlm("to_log", "")
            if actual != current:
                self.fail(f"[{case.label}] {actual} runs, expected {current}")
