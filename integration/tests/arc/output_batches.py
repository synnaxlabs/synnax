#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from dataclasses import dataclass, field

import synnax as sy
from framework.utils import create_channel, create_virtual_channels
from tests.arc.arc import ArcCase

ARC_OUTPUT_BATCHES_SOURCE = """
// Runs one time for each sample of a batch. A sample of 0 fails the batch.
func split() {v f64} (low f64, high f64, quotient i32, count i64) {
    n i64 $= 0
    n = n + 1
    quotient = 100 / i32(v)
    if v < 50.0 {
        low = v
    } else {
        high = v
    }
    count = n
}

ob_in -> split() -> {
    low: ob_low,
    high: ob_high,
    quotient: ob_quotient,
    count: ob_count
}
"""

COLLECT_TIMEOUT = 15 * sy.TimeSpan.SECOND
OUTPUTS = [
    ("ob_low", sy.DataType.FLOAT64),
    ("ob_high", sy.DataType.FLOAT64),
    ("ob_quotient", sy.DataType.INT32),
    ("ob_count", sy.DataType.INT64),
]


@dataclass
class BatchCase:
    label: str
    values: list[float]
    low: list[float] = field(default_factory=list)
    high: list[float] = field(default_factory=list)
    quotient: list[float] = field(default_factory=list)
    count: list[float] = field(default_factory=list)


CASES = [
    BatchCase(
        "BothOutputs",
        [1, 60, 2, 70, 80],
        low=[1, 2],
        high=[60, 70, 80],
        quotient=[100, 1, 50, 1, 1],
        count=[1, 2, 3, 4, 5],
    ),
    BatchCase("LowOnly", [4, 5], low=[4, 5], quotient=[25, 20], count=[6, 7]),
    BatchCase("HighOnly", [90], high=[90], quotient=[1], count=[8]),
    # The samples before the failure give no output, but the count keeps them.
    BatchCase("Failure", [10, 0, 95]),
    BatchCase(
        "AfterFailure",
        [20, 99],
        low=[20],
        high=[99],
        quotient=[5, 1],
        count=[11, 12],
    ),
]


class OutputBatches(ArcCase):
    """A function with several outputs runs once for each sample of a batch.

    - Each output gives only the samples that wrote it, in order.
    - An output that no sample wrote gives nothing.
    - A batch that fails gives nothing on each output, and keeps the stateful variable
      that its samples wrote.
    """

    arc_source = ARC_OUTPUT_BATCHES_SOURCE
    arc_name_prefix = "ArcOutputBatches"
    start_cmd_channel = "start_output_batches_cmd"
    subscribe_channels = [name for name, _ in OUTPUTS]
    collect_task_status = True

    def setup(self) -> None:
        create_channel(self.client, "ob_in", data_type=sy.DataType.FLOAT64)
        create_virtual_channels(self.client, OUTPUTS)
        super().setup()

    def _write(self, writer: sy.Writer, values: list[float]) -> None:
        """Write values as one batch."""
        now = sy.Timestamp.now()
        stamps = [now + i * sy.TimeSpan.MICROSECOND for i in range(len(values))]
        writer.write({"time": stamps, "ob_in": values})

    def _collect(
        self,
        stream: sy.Streamer,
        got: dict[str, list[float]],
        want: dict[str, list[float]],
    ) -> None:
        """Read stream into got until each output has as many samples as in want."""
        timer = sy.Timer()
        while timer.elapsed() < COLLECT_TIMEOUT and any(
            len(got[name]) < len(want[name]) for name in want
        ):
            frame = stream.read(timeout=1)
            if frame is None:
                continue
            for name, values in got.items():
                if name in frame:
                    values.extend(frame[name].to_numpy().tolist())

    def verify_sequence_execution(self) -> None:
        key = self.task_key(self.arc_name)
        got: dict[str, list[float]] = {name: [] for name, _ in OUTPUTS}
        want: dict[str, list[float]] = {name: [] for name, _ in OUTPUTS}
        with (
            self.client.open_streamer(list(got)) as stream,
            self.client.open_writer(
                sy.Timestamp.now(), "ob_in", enable_auto_commit=True
            ) as writer,
        ):
            for case in CASES:
                self.log(f"[{case.label}] Writing {case.values}")
                self._write(writer, case.values)
                if not case.count:
                    # An output of the failed batch shows in the next comparison.
                    if not self.wait_for_task_status(key, "integer divide by zero"):
                        self.fail(f"[{case.label}] the task reported no failure")
                    continue
                want["ob_low"] += case.low
                want["ob_high"] += case.high
                want["ob_quotient"] += case.quotient
                want["ob_count"] += case.count
                self._collect(stream, got, want)
                if got != want:
                    self.fail(f"[{case.label}] got {got}, expected {want}")
