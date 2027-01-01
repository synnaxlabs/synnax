#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import math
from collections.abc import Callable

import synnax as sy
from framework.utils import create_channel, create_channels
from tests.arc.arc import ArcCase
from x import random_name

SECOND = sy.TimeSpan.SECOND
# The steps are uneven, and each filter must weight a sample by its own step.
SAMPLES = [(0.0, 3.0), (0.1, 5.0), (0.15, 5.0), (0.45, 1.0), (0.5, 2.0)]
"""The seconds after the first sample, and the value, of each sample."""
FRAME_SIZES = [3, 2]
"""The number of samples in each frame. A filter keeps its state between frames."""
TOLERANCE = 1e-9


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


class StlFilters(ArcCase):
    """math.low_pass, math.high_pass, and math.band_pass filter a channel.

    - Each filter gives one value for each sample.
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
        self.input = f"filter_in_{tag}"
        self.outputs = {
            call: f"{call.split('(')[0]}_out_{tag}_{i}"
            for i, call in enumerate(FILTERS)
        }
        flows = "\n".join(
            f"{self.input} -> math.{call} -> {out}"
            for call, out in self.outputs.items()
        )
        self.arc_source = f"import math\n{flows}\n"
        self.subscribe_channels = list(self.outputs.values())
        create_channel(self.client, self.input, data_type=sy.DataType.FLOAT64)
        create_channels(
            self.client,
            [(name, sy.DataType.FLOAT64) for name in self.subscribe_channels],
        )
        super().setup()

    def _verify_output(
        self, channel: str, want: list[float], since: sy.Timestamp
    ) -> None:
        got: list[float] = []

        def stored() -> bool | None:
            nonlocal got
            frame = self.client.read(sy.TimeRange(since, sy.Timestamp.MAX), [channel])
            got = frame[channel].to_numpy().tolist()
            return len(got) >= len(want) or None

        sy.poll(stored, timeout=10 * SECOND, interval=0.05)
        if len(got) != len(want) or any(
            abs(g - w) > TOLERANCE for g, w in zip(got, want, strict=True)
        ):
            self.fail(f"{channel} holds {got}, expected {want}")

    def verify_sequence_execution(self) -> None:
        since = sy.Timestamp.now()
        # Stamps a minute ahead never fall before the task started.
        start = since + 60 * SECOND
        with self.client.open_writer(
            start=start,
            channels=[self.input],
            enable_auto_commit=True,
        ) as w:
            first = 0
            for size in FRAME_SIZES:
                frame = SAMPLES[first : first + size]
                stamps = [start + SECOND * offset for offset, _ in frame]
                w.write({"time": stamps, self.input: [value for _, value in frame]})
                first += size
        values = [value for _, value in SAMPLES]
        for call, expected in FILTERS.items():
            self.log(f"=== math.{call} ===")
            self._verify_output(self.outputs[call], expected(values), since)
