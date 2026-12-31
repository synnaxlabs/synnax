#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import math
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

import synnax as sy
from framework.utils import create_channels
from tests.arc.arc import ArcCase
from x import random_name

SECOND = sy.TimeSpan.SECOND
# The steps are uneven, and each filter must weight a sample by its own step.
SAMPLES = [(0.0, 3.0), (0.1, 5.0), (0.15, 5.0), (0.45, 1.0), (0.5, 2.0)]
"""The seconds after the first sample, and the value, of each sample."""
FIRST_FRAME = 3
"""The number of samples in the first of the two frames of an input. A filter keeps its
state between frames."""
TOLERANCE = 1e-9
VECTORS = Path(__file__).parents[3] / "x/testdata/filter/butterworth.json"
"""The vectors for orders above 1, which the specs of both runtimes share."""


def low_pass(values: list[float], cutoff: float) -> list[float]:
    """Return the first-order low-pass of values at the stamps of SAMPLES."""
    out = values[:1]
    for i in range(1, len(values)):
        step = SAMPLES[i][0] - SAMPLES[i - 1][0]
        weight = 1 - math.exp(-2 * math.pi * cutoff * step)
        out.append(out[-1] + weight * (values[i] - out[-1]))
    return out


def high_pass(values: list[float], cutoff: float) -> list[float]:
    """Return the first-order high-pass of values at the stamps of SAMPLES."""
    low = low_pass(values, cutoff)
    return [value - smooth for value, smooth in zip(values, low, strict=True)]


FILTERS: dict[str, Callable[[list[float]], list[float]]] = {
    "low_pass(cutoff=1hz)": lambda x: low_pass(x, 1),
    "high_pass(cutoff=1hz)": lambda x: high_pass(x, 1),
    "band_pass(low=1hz, high=2hz)": lambda x: low_pass(high_pass(x, 1), 2),
}
"""Each filter call, and the function that gives its expected output."""

PASS_ALL = {
    "low_pass": "low_pass(cutoff=1000000000hz)",
    "high_pass": "high_pass(cutoff=0.000001hz)",
    "band_pass": "band_pass(low=0.000001hz, high=1000000000hz)",
}
"""A call of each filter with cutoffs that pass a step whole."""
BAR = 6.894757293168362
"""100 psi in bar."""


@dataclass
class Flow:
    """A filter call, the samples of its input, and the output it must give."""

    call: str
    offsets: list[sy.TimeSpan]
    values: list[float]
    expected: list[float]
    input: str = ""
    output: str = ""


def first_order_flows() -> list[Flow]:
    offsets = [SECOND * offset for offset, _ in SAMPLES]
    values = [value for _, value in SAMPLES]
    return [
        Flow(call, offsets, values, expected(values))
        for call, expected in FILTERS.items()
    ]


def higher_order_flows() -> list[Flow]:
    doc = json.loads(VECTORS.read_text())
    flows = []
    for case in doc["cases"]:
        args = [f"{k}={case[k]}hz" for k in ("cutoff", "low", "high") if k in case]
        args.append(f"order={case['order']}")
        flows.append(
            Flow(
                call=f"{case['filter']}({', '.join(args)})",
                offsets=[sy.TimeSpan(stamp) for stamp in case["stamps"]],
                values=doc["values"],
                expected=case["expected"],
            )
        )
    return flows


class StlFilters(ArcCase):
    """math.low_pass, math.high_pass, and math.band_pass filter a channel.

    - Each filter gives one value for each sample, at order 1 and at higher orders.
    - Uneven time steps and a new frame keep the output exact.
    """

    arc_name_prefix = "ArcStlFilters"
    start_cmd_channel = "start_stl_filters_cmd"

    def run(self) -> None:
        super().run()
        self.verify_units()

    def create_units(self) -> None:
        """Create a channel in psi, and one in bar for the output of each filter."""
        tag = random_name()
        self.psi = f"filter_psi_{tag}"
        self.bars = {f"{name}_bar_{tag}": call for name, call in PASS_ALL.items()}
        units = [(self.psi, "psi"), *((bar, "bar") for bar in self.bars)]
        self.client.channels.create(
            [
                sy.Channel(
                    name=name, data_type=sy.DataType.FLOAT64, virtual=True, unit=unit
                )
                for name, unit in units
            ]
        )
        # The stream opens after setup, and a later subscription does not reach it.
        self.subscribe(list(self.bars))

    def verify_units(self) -> None:
        """Check that the output of each filter converts from psi to bar."""
        flows = "\n".join(
            f"{self.psi} -> math.{call} -> {bar}" for bar, call in self.bars.items()
        )
        self.load_arc(f"import math\n{flows}\n", name_prefix="ArcFilterUnits")
        for value, expected in ((0.0, 0.0), (100.0, BAR)):
            self.log(f"Writing {value} psi")
            self.writer.write(self.psi, value)
            for bar in self.bars:
                self.wait_for_near(bar, expected, tolerance=1e-3)

    def setup(self) -> None:
        self.create_units()
        tag = random_name()
        self.flows = first_order_flows() + higher_order_flows()
        for i, flow in enumerate(self.flows):
            flow.input = f"filter_in_{tag}_{i}"
            flow.output = f"filter_out_{tag}_{i}"
        lines = [f"{f.input} -> math.{f.call} -> {f.output}" for f in self.flows]
        self.arc_source = "\n".join(["import math", *lines, ""])
        self.subscribe_channels = [flow.output for flow in self.flows]
        for flow in self.flows:
            # Each input has its own stamps, so each needs its own index.
            index = self.client.channels.create(
                name=f"{flow.input}_time",
                data_type=sy.DataType.TIMESTAMP,
                is_index=True,
            )
            self.client.channels.create(
                name=flow.input, data_type=sy.DataType.FLOAT64, index=index.key
            )
        create_channels(
            self.client,
            [(name, sy.DataType.FLOAT64) for name in self.subscribe_channels],
        )
        super().setup()

    def _write(self, flow: Flow, start: sy.Timestamp) -> None:
        time = f"{flow.input}_time"
        with self.client.open_writer(
            start=start, channels=[time, flow.input], enable_auto_commit=True
        ) as w:
            for part in (slice(0, FIRST_FRAME), slice(FIRST_FRAME, None)):
                stamps = [start + offset for offset in flow.offsets[part]]
                w.write({time: stamps, flow.input: flow.values[part]})

    def _verify(self, flow: Flow, since: sy.Timestamp) -> None:
        got: list[float] = []

        def stored() -> bool | None:
            nonlocal got
            window = sy.TimeRange(since, sy.Timestamp.MAX)
            frame = self.client.read(window, [flow.output])
            got = frame[flow.output].to_numpy().tolist()
            return len(got) >= len(flow.expected) or None

        sy.poll(stored, timeout=10 * SECOND, interval=0.05)
        if len(got) != len(flow.expected) or any(
            abs(g - w) > TOLERANCE for g, w in zip(got, flow.expected, strict=True)
        ):
            self.fail(f"math.{flow.call} gave {got}, expected {flow.expected}")

    def verify_sequence_execution(self) -> None:
        since = sy.Timestamp.now()
        # Stamps a minute ahead never fall before the task started.
        start = since + 60 * SECOND
        for flow in self.flows:
            self.log(f"=== math.{flow.call} ===")
            self._write(flow, start)
            self._verify(flow, since)
