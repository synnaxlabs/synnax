#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence

import numpy as np

import synnax as sy
from framework.utils import create_channel, create_virtual_channels
from tests.arc.arc import ArcCase
from x import random_name

# STORED is the name of a new stored channel for each run.
ARC_CHAN_SERIES_SOURCE = """
import time

struct link {
    from chan series f64,
    to   chan series f64,
}

func copy(from chan series f64, to chan series f64, n chan i64) {
    to = from
    n = len(from)
}

func copy_link(l link) {
    l.to = l.from
}

func copy_variable(to chan series f64) {
    from chan series f64 := cs_in
    to = from
}

func copy_text(from chan series str, to chan series str) {
    to = from
}

func batch(from chan series f64) {v f64} f64 {
    return v * 100.0 + f64(len(from))
}

func pair() {v f64} series f64 {
    return [v, v + 0.5]
}

func pair_batch(from chan series f64) {s series f64} f64 {
    return (s[0] + s[1]) * 100.0 + f64(len(from))
}

// ──── one run for each batch ────
cs_in -> batch(cs_in) -> cs_batch
cs_in -> pair() -> pair_batch(cs_in) -> cs_pair_batch

// ──── readers at three rates ────
time.interval(200ms) -> copy(cs_in, cs_slow, cs_slow_n)
cs_tick -> copy(cs_in, STORED, cs_tick_n)
cs_rare -> copy(cs_in, cs_rare_out, cs_rare_n)

// ──── a struct field, a variable, and strings ────
cs_tick -> copy_link(link{from = cs_in, to = cs_link})
cs_tick -> copy_variable(cs_variable)
cs_tick -> copy_text(cs_text_in, cs_text_out)

// ──── a stage that stops and starts again ────
start_chan_series_cmd => main()

sequence main() {
    stage reading {
        "reading" -> cs_log
        cs_stage_tick -> copy(cs_in, cs_stage, cs_stage_n)
        cs_pause == 1 => paused
    }
    stage paused {
        "paused" -> cs_log
        cs_resume == 1 => reading
    }
}
"""

F64, I64, U8, STR = (
    sy.DataType.FLOAT64,
    sy.DataType.INT64,
    sy.DataType.UINT8,
    sy.DataType.STRING,
)
INPUTS = [
    ("cs_in", F64),
    ("cs_text_in", STR),
    ("cs_tick", U8),
    ("cs_rare", U8),
    ("cs_stage_tick", U8),
    ("cs_pause", U8),
    ("cs_resume", U8),
]
OUTPUTS = [
    ("cs_batch", F64),
    ("cs_pair_batch", F64),
    ("cs_slow", F64),
    ("cs_slow_n", I64),
    ("cs_tick_n", I64),
    ("cs_rare_out", F64),
    ("cs_rare_n", I64),
    ("cs_link", F64),
    ("cs_variable", F64),
    ("cs_text_out", STR),
    ("cs_stage", F64),
    ("cs_stage_n", I64),
]
TIMEOUT = 10 * sy.TimeSpan.SECOND


class ChanSeries(ArcCase):
    """A function that reads a ``chan series`` must get each sample one time.

    The case sends each batch only after the program ran for the batch before it, so
    no two batches of ``cs_in`` wait at once.

    1. Each batch gives one run of ``batch``, with the last sample and the length. It
       also gives one run of ``pair_batch``, with the series of the last sample.
    2. Readers at an interval, at each tick, and at a rare trigger all get every sample,
       and so do a struct field and a variable. A read with no new sample is empty, and
       a write of it writes nothing.
    3. A write to a stored channel stamps its samples 1 ns apart.
    4. A stage that starts again gets no sample from before its first run.
    """

    arc_source = ""
    arc_name_prefix = "ArcChanSeries"
    start_cmd_channel = "start_chan_series_cmd"
    subscribe_channels = ["cs_log"]

    def setup(self) -> None:
        self._stored = f"cs_stored_{random_name()}"
        self.arc_source = ARC_CHAN_SERIES_SOURCE.replace("STORED", self._stored)
        create_channel(self.client, self._stored, data_type=F64)
        create_virtual_channels(self.client, [*INPUTS, *OUTPUTS, ("cs_log", STR)])
        self._got: dict[str, list[object]] = {
            name: [] for name in [self._stored, *(name for name, _ in OUTPUTS)]
        }
        self._stamps: list[int] = []
        self._sent: list[float] = []
        self._batches: list[float] = []
        self._pair_batches: list[float] = []
        super().setup()

    def verify_sequence_execution(self) -> None:
        self.wait_for_eq("cs_log", "reading")
        with (
            self.client.open_streamer(list(self._got)) as self._stream,
            self.client.open_writer(
                sy.Timestamp.now(), [name for name, _ in INPUTS]
            ) as self._input,
        ):
            self._verify_first_runs()
            self._verify_reads()
            self._verify_stage()
            self._verify_every_sample()
        self._verify_stamps()

    def _verify_first_runs(self) -> None:
        self.log("Running each reader one time, so that it gets all samples after it")
        self._run("cs_tick", "cs_tick_n", [0])
        self._run("cs_rare", "cs_rare_n", [0])
        self._run("cs_stage_tick", "cs_stage_n", [0])
        self._read_until("cs_slow_n", 1)

    def _verify_reads(self) -> None:
        self.log("Sending batches; a tick must read each new sample")
        self._input.write({"cs_text_in": ["a", "", "bc"]})
        self._send(1, 2, 3)
        self._run("cs_tick", "cs_tick_n", [0, 3])
        self._run("cs_tick", "cs_tick_n", [0, 3, 0])
        self._send(4)
        self._send(5, 6)
        self._run("cs_tick", "cs_tick_n", [0, 3, 0, 3])
        self._run("cs_rare", "cs_rare_n", [0, 6])

    def _verify_stage(self) -> None:
        self.log("Stopping the stage; it must forget the samples that it did not read")
        self._run("cs_stage_tick", "cs_stage_n", [0, 6])
        self._send(7)
        self._input.write({"cs_pause": 1})
        self.wait_for_eq("cs_log", "paused")
        self._send(8, 9)
        self._input.write({"cs_resume": 1})
        self.wait_for_eq("cs_log", "reading")
        self._run("cs_stage_tick", "cs_stage_n", [0, 6, 0])
        self._send(10)
        self._run("cs_stage_tick", "cs_stage_n", [0, 6, 0, 1])
        self._read_until("cs_stage", 7)
        self._expect("cs_stage", [1, 2, 3, 4, 5, 6, 10])

    def _verify_every_sample(self) -> None:
        self.log("Each reader must have each sample one time")
        self._run("cs_tick", "cs_tick_n", [0, 3, 0, 3, 4])
        self._run("cs_rare", "cs_rare_n", [0, 6, 4])
        readers = [self._stored, "cs_rare_out", "cs_link", "cs_variable", "cs_slow"]
        for reader in readers:
            self._read_until(reader, len(self._sent))
        self._read_until("cs_text_out", 3)
        # Two more runs of the slowest reader show that no sample comes again.
        self._read_until("cs_slow_n", len(self._got["cs_slow_n"]) + 2)
        for reader in readers:
            self._expect(reader, self._sent)
        self._expect("cs_text_out", ["a", "", "bc"])

    def _verify_stamps(self) -> None:
        self.log("The samples of one write must be 1 ns apart")
        steps = np.diff(self._stamps).tolist()
        # The writes held the samples 1 to 3, 4 to 6, and 7 to 10.
        for i, step in enumerate(steps):
            between_writes = i in (2, 5)
            if (step <= 1) if between_writes else (step != 1):
                self.fail(f"step {i} of the stamps is {step} ns, in {steps}")

    def _send(self, *values: float) -> None:
        """Write a batch to cs_in, and check that it gave one run of each reader."""
        self._input.write({"cs_in": [float(v) for v in values]})
        self._sent.extend(values)
        self._batches.append(values[-1] * 100 + len(values))
        self._read_until("cs_batch", len(self._batches))
        self._expect("cs_batch", self._batches)
        self._pair_batches.append((2 * values[-1] + 0.5) * 100 + len(values))
        self._read_until("cs_pair_batch", len(self._pair_batches))
        self._expect("cs_pair_batch", self._pair_batches)

    def _run(self, trigger: str, count: str, expected: Sequence[int]) -> None:
        """Run the reader of trigger, and check how many samples each run got."""
        self._input.write({trigger: 1})
        self._read_until(count, len(expected))
        self._expect(count, expected)

    def _expect(self, name: str, expected: Sequence[object]) -> None:
        if self._got[name] != list(expected):
            self.fail(f"{name} is {self._got[name]}, not {expected}")

    def _read_until(self, name: str, count: int) -> None:
        """Read the outputs until name has count samples."""
        timer = sy.Timer()
        while len(self._got[name]) < count:
            if timer.elapsed() > TIMEOUT:
                self.fail(f"{name} has {self._got[name]}, not {count} samples")
            frame = self._stream.read(timeout=0.5)
            if frame is None:
                continue
            for key, got in self._got.items():
                if key in frame:
                    got.extend(frame[key])
            if self._stored in frame:
                self._stamps.extend(
                    int(v) for v in frame.time(self._stored).to_numpy().astype(np.int64)
                )
