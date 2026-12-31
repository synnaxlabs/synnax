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

ARC_WAITING_BATCHES = """
start_waiting_batches_cmd => press()

func same() {v f64} f64 {
    return v
}

// ──── one channel ────
wb_one -> wb_one_out
wb_one * 10.0 -> wb_one_scaled
wb_one -> same() -> wb_one_same

// ──── two channels ────
wb_left -> wb_left_out
wb_right -> wb_right_out
wb_left + wb_right -> wb_sum

// ──── transition ────
sequence press() {
    stage wait {
        1 -> wb_ready
        wb_press == 1.0 => next
    }
    stage pressed {
        1 -> wb_pressed
    }
}
"""

COLLECT_TIMEOUT = 15 * sy.TimeSpan.SECOND

INPUTS = ["wb_one", "wb_left", "wb_right", "wb_press"]
ONE_OUTPUTS = ["wb_one_out", "wb_one_scaled", "wb_one_same"]
TWO_OUTPUTS = ["wb_left_out", "wb_right_out", "wb_sum"]
STAGE_OUTPUTS = ["wb_ready", "wb_pressed"]


class WaitingBatches(ArcCase):
    """Batches of a virtual channel that arrive in one frame each get a cycle.

    Each write is one frame that holds several series of a channel, so the batches
    always arrive together. Each flow must give each batch once, in order.
    """

    arc_source = ARC_WAITING_BATCHES
    arc_name_prefix = "ArcWaitingBatches"
    start_cmd_channel = "start_waiting_batches_cmd"
    subscribe_channels = STAGE_OUTPUTS

    def setup(self) -> None:
        create_virtual_channels(
            self.client,
            [(name, sy.DataType.FLOAT64) for name in INPUTS + ONE_OUTPUTS + TWO_OUTPUTS]
            + [(name, sy.DataType.UINT8) for name in STAGE_OUTPUTS],
        )
        super().setup()

    def _write_together(self, batches: list[tuple[str, list[float]]]) -> None:
        """Write batches in one frame, in order."""
        names = [name for name, _ in batches]
        with self.client.open_writer(
            sy.Timestamp.now(), list(dict.fromkeys(names))
        ) as w:
            w.write(
                sy.Frame(
                    names,
                    [
                        sy.Series(values, data_type=sy.DataType.FLOAT64)
                        for _, values in batches
                    ],
                )
            )

    def _verify(
        self, batches: list[tuple[str, list[float]]], want: dict[str, list[float]]
    ) -> None:
        """Write batches in one frame, and fail unless each channel of want gets
        exactly its values."""
        got: dict[str, list[float]] = {name: [] for name in want}
        with self.client.open_streamer(list(want)) as streamer:
            self._write_together(batches)
            timer = sy.Timer()
            while timer.elapsed() < COLLECT_TIMEOUT and any(
                len(got[name]) < len(want[name]) for name in want
            ):
                frame = streamer.read(timeout=1)
                if frame is None:
                    continue
                for name, values in got.items():
                    if name in frame:
                        values.extend(frame[name].to_numpy().tolist())
        if got != want:
            self.fail(f"the flows gave {got}, expected {want}")

    def _verify_one_channel(self) -> None:
        self.log("=== Batches of one channel ===")
        values = [float(i) for i in range(1, 21)]
        self._verify(
            [("wb_one", [v]) for v in values],
            {
                "wb_one_out": values,
                "wb_one_scaled": [v * 10 for v in values],
                "wb_one_same": values,
            },
        )

    def _verify_two_channels(self) -> None:
        self.log("=== Batches of two channels ===")
        lefts = [float(i) for i in range(1, 11)]
        rights = [v * 100 for v in lefts]
        self._verify(
            [
                batch
                for left, right in zip(lefts, rights, strict=True)
                for batch in (("wb_left", [left]), ("wb_right", [right]))
            ],
            {
                "wb_left_out": lefts,
                "wb_right_out": rights,
                "wb_sum": [a + b for a, b in zip(lefts, rights, strict=True)],
            },
        )

    def _verify_transition(self) -> None:
        self.log("=== A press and its release in one frame ===")
        self.wait_for_eq("wb_ready", 1)
        self._write_together([("wb_press", [1.0]), ("wb_press", [0.0])])
        self.wait_for_eq("wb_pressed", 1)

    def verify_sequence_execution(self) -> None:
        self._verify_one_channel()
        self._verify_two_channels()
        self._verify_transition()
