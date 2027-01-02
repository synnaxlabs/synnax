#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import operator
from collections.abc import Callable
from dataclasses import dataclass, field

import synnax as sy
from framework.utils import create_channel, create_channels
from tests.arc.arc import ArcCase
from x import random_name

SECOND = sy.TimeSpan.SECOND
LIMIT = 3.0
BATCHES = [[1.0, 3.0, 5.0], [4.0, 2.0, 3.0, 9.0]]
START_VALUE = 7.0


@dataclass
class Comparison:
    """A comparison that the upgrade writes as a call of a declared function."""

    name: str
    sign: str
    compare: Callable[[float, float], bool]
    out: str = field(default="", init=False)

    @property
    def source(self) -> str:
        return (
            f"func {self.name}_f64(b f64) {{a f64}} bool {{\n"
            f"    return a {self.sign} b\n"
            "}\n"
        )


class StoredCalls(ArcCase):
    """The text that the upgrade writes for the calls of an older release.

    Each flow is the text that replaces a call of on, write, or a comparison. The test
    stamps each sample of x, so it knows the exact values and times of each output.
    """

    arc_name_prefix = "ArcStoredCalls"
    start_cmd_channel = "start_stored_calls_cmd"

    def setup(self) -> None:
        tag = random_name()
        self.x = f"sc_x_{tag}"
        self.start = f"sc_start_{tag}"
        self.copy = f"sc_copy_{tag}"
        self.written = f"sc_written_{tag}"
        self.count = f"sc_count_{tag}"
        self.newest = f"sc_newest_{tag}"
        self.started = f"sc_started_{tag}"
        self.comparisons = [
            Comparison("gt", ">", operator.gt),
            Comparison("ge", ">=", operator.ge),
            Comparison("lt", "<", operator.lt),
            Comparison("le", "<=", operator.le),
            Comparison("eq", "==", operator.eq),
            Comparison("ne", "!=", operator.ne),
        ]
        for c in self.comparisons:
            c.out = f"sc_{c.name}_{tag}"
        flows = "\n".join(
            f"{self.x} -> {c.name}_f64(b={LIMIT}) -> {c.out}" for c in self.comparisons
        )
        self.arc_source = f"""
import time

// ──── a read or a write is the name of the channel ────
{self.x} -> {self.copy}

// ──── a write that feeds another node ────
{self.x} -> pass_f64() -> {{value: {self.written}, value: one_f64() -> {self.count}}}

// ──── a read that another node starts ────
{self.start} -> newest_f64(c={self.x}) -> {self.newest}
{self.start} -> {self.started}

// ──── comparisons ────
{flows}

func pass_f64() {{v f64}} (value f64) {{
    value = v
}}

func one_f64() {{v f64}} u8 {{
    return 1
}}

func newest_f64(c chan f64) (v f64) {{
    if time.of(c) > 0 {{
        v = c
    }}
}}

{"".join(c.source for c in self.comparisons)}"""
        self.subscribe_channels = [self.copy, self.count, self.newest] + [
            c.out for c in self.comparisons
        ]
        for name in [self.x, self.start]:
            create_channel(self.client, name, data_type=sy.DataType.FLOAT64)
        create_channels(
            self.client,
            [
                (self.copy, sy.DataType.FLOAT64),
                (self.written, sy.DataType.FLOAT64),
                (self.newest, sy.DataType.FLOAT64),
                (self.started, sy.DataType.FLOAT64),
                (self.count, sy.DataType.UINT8),
            ]
            + [(c.out, sy.DataType.BOOLEAN) for c in self.comparisons],
        )
        super().setup()

    def _expect(
        self,
        channel: str,
        times: list[sy.Timestamp],
        values: list[float],
        timed: bool = True,
    ) -> None:
        """Fail unless channel holds exactly values, at times when timed."""
        want = [(int(t), v) for t, v in zip(times, values, strict=True)]
        got: list[tuple[int, float]] = []

        def stored() -> bool | None:
            nonlocal got
            frame = self.client.read(sy.TimeRange.MAX, [channel])
            got = [
                (int(t), float(v))
                for t, v in zip(
                    frame.time(channel).to_numpy().tolist(),
                    frame[channel].to_numpy().tolist(),
                    strict=True,
                )
            ]
            return len(got) >= len(want) or None

        # A sample can stream before the Core stores it.
        sy.poll(stored, timeout=15, interval=0.05)
        if not timed:
            got, want = [(0, v) for _, v in got], [(0, v) for _, v in want]
        if got != want:
            self.fail(f"{channel} holds {got}, expected {want}")

    def _write(
        self, channel: str, batches: list[tuple[list[sy.Timestamp], list[float]]]
    ) -> None:
        with self.client.open_writer(
            start=batches[0][0][0], channels=[channel], enable_auto_commit=True
        ) as w:
            for times, values in batches:
                w.write({"time": times, channel: values})

    def verify_sequence_execution(self) -> None:
        # Stamps a minute ahead stay apart from the stamps that the runtime gives, and
        # never fall before the task started.
        early = sy.Timestamp.now() + 60 * SECOND
        # x has no value yet, so this start must write nothing to newest. The copy shows
        # that the runtime handled it before x gets one.
        self._write(self.start, [([early], [START_VALUE])])
        self._expect(self.started, [early], [START_VALUE])
        first = early + SECOND
        batches: list[tuple[list[sy.Timestamp], list[float]]] = []
        for values in BATCHES:
            at = first + sum(len(b) for _, b in batches) * SECOND
            batches.append(([at + i * SECOND for i in range(len(values))], values))
        self._write(self.x, batches)
        times = [t for stamps, _ in batches for t in stamps]
        values = [v for _, batch in batches for v in batch]

        self.log("=== A read or a write by name ===")
        self._expect(self.copy, times, values)

        self.log("=== A write that feeds another node ===")
        self._expect(self.written, times, values)
        self._expect(self.count, times, [1.0] * len(times))

        self.log("=== Comparisons ===")
        for c in self.comparisons:
            self._expect(c.out, times, [float(c.compare(v, LIMIT)) for v in values])

        self.log("=== A read that another node starts ===")
        started = times[-1] + SECOND
        self._write(self.start, [([started], [START_VALUE])])
        # The runtime gives this value the time of its cycle.
        self._expect(self.newest, [started], [values[-1]], timed=False)
