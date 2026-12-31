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
from framework.utils import create_channels, create_virtual_channels
from tests.arc.arc import ArcCase

ARC_SERIES_FLOW_SOURCE = """
// 0 gives an empty series.
func pair() {v f64} series f64 {
    if v == 0.0 {
        s := [v]
        return s[0:0]
    }
    return [v, v + 0.5]
}

func negate() {s series f64} series f64 {
    return -s
}

func show() {s series f64} str {
    r := "<"
    for e := s {
        r = r + f"{e};"
    }
    return r + ">"
}

// ──── between functions ────
sf_edge_in -> pair() -> negate() -> show() -> sf_edge_out

// ──── to a channel ────
sf_items_in -> pair() -> sf_items_out
sf_items_in -> pair() -> show() -> sf_items_seen

// ──── empty series in a sequence ────
sequence sf_run() {
    1 -> sf_seq_ready
    sf_seq_in -> pair() -> sf_seq_out
    stage last {
        1 -> sf_seq_done
    }
}
start_series_flow_cmd => sf_run()
"""


@dataclass
class EdgeCase:
    label: str
    value: float
    expected: str


# Consecutive expectations differ, so each wait proves a new write landed.
EDGE_CASES = [
    EdgeCase("First", 1, "<-1;-1.5;>"),
    EdgeCase("Empty", 0, "<>"),
    EdgeCase("AfterEmpty", 2, "<-2;-2.5;>"),
]


@dataclass
class ItemsCase:
    label: str
    value: float
    seen: str
    # All that the channel holds after the write.
    stored: list[float]


ITEMS_CASES = [
    ItemsCase("First", 1, "<1;1.5;>", [1, 1.5]),
    ItemsCase("Empty", 0, "<>", [1, 1.5]),
    ItemsCase("AfterEmpty", 2, "<2;2.5;>", [1, 1.5, 2, 2.5]),
]

INPUTS = [
    ("sf_edge_in", sy.DataType.FLOAT64),
    ("sf_items_in", sy.DataType.FLOAT64),
    ("sf_seq_in", sy.DataType.FLOAT64),
]
OUTPUTS = [
    ("sf_edge_out", sy.DataType.STRING),
    ("sf_items_seen", sy.DataType.STRING),
    ("sf_seq_ready", sy.DataType.UINT8),
    ("sf_seq_done", sy.DataType.UINT8),
]
STORED = [
    ("sf_items_out", sy.DataType.FLOAT64),
    ("sf_seq_out", sy.DataType.FLOAT64),
]


class SeriesFlow(ArcCase):
    """A flow carries a whole series.

    - A function runs once for each series, also for an empty one.
    - A channel gets each item of a series 1 ns apart, and nothing from an empty one.
    - A sequence moves on after a step that writes an empty series to a channel.
    """

    arc_source = ARC_SERIES_FLOW_SOURCE
    arc_name_prefix = "ArcSeriesFlow"
    start_cmd_channel = "start_series_flow_cmd"
    subscribe_channels = [name for name, _ in OUTPUTS]

    def setup(self) -> None:
        create_virtual_channels(self.client, INPUTS + OUTPUTS)
        create_channels(self.client, STORED)
        # The stored channels keep the samples of earlier runs.
        self.since = sy.Timestamp.now()
        super().setup()

    def _read(self, channel: str) -> sy.Frame:
        return self.client.read(sy.TimeRange(self.since, sy.Timestamp.MAX), [channel])

    def _verify_edge(self) -> None:
        self.log("=== Between functions ===")
        for case in EDGE_CASES:
            self.log(f"[{case.label}] Writing {case.value} to sf_edge_in")
            self.writer.write("sf_edge_in", case.value)
            self.wait_for_eq("sf_edge_out", case.expected)

    def _wait_for_items(self, want: list[float]) -> None:
        got: list[float] = []

        def stored() -> bool | None:
            nonlocal got
            got = self._read("sf_items_out")["sf_items_out"].to_numpy().tolist()
            return len(got) >= len(want) or None

        sy.poll(stored, timeout=5 * sy.TimeSpan.SECOND, interval=0.05)
        if got != want:
            self.fail(f"sf_items_out holds {got}, expected {want}")

    def _verify_items(self) -> None:
        self.log("=== To a channel ===")
        for case in ITEMS_CASES:
            self.log(f"[{case.label}] Writing {case.value} to sf_items_in")
            self.writer.write("sf_items_in", case.value)
            self.wait_for_eq("sf_items_seen", case.seen)
            self._wait_for_items(case.stored)
        stamps = self._read("sf_items_out").time("sf_items_out").to_numpy()
        stamps = stamps.astype("int64").tolist()
        for i in range(0, len(stamps), 2):
            if stamps[i + 1] - stamps[i] != 1:
                self.fail(f"items {i} and {i + 1} are not 1 ns apart: {stamps}")

    def _verify_sequence(self) -> None:
        self.log("=== Empty series in a sequence ===")
        self.wait_for_eq("sf_seq_ready", 1)
        self.writer.write("sf_seq_in", 0)
        self.wait_for_eq("sf_seq_done", 1)
        got = self._read("sf_seq_out")["sf_seq_out"]
        if len(got) != 0:
            self.fail(f"sf_seq_out={got} after an empty series")

    def verify_sequence_execution(self) -> None:
        self._verify_edge()
        self._verify_items()
        self._verify_sequence()
