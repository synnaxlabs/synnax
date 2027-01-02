#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from framework.utils import create_channel, create_channels
from tests.arc.arc import ArcCase
from x import random_name

SECOND = sy.TimeSpan.SECOND
# The steps are uneven, so a window of samples and a window of time hold different ones.
SAMPLES = [(0.0, 1.0), (1.0, 2.0), (2.0, 6.0), (5.0, 10.0), (5.5, 20.0)]
"""The seconds after the first sample, and the value, of each sample."""
FRAME_SIZES = [3, 2]
"""The number of samples in each frame. A window goes on over the end of a frame."""
BAR = 6.894757293168362
"""100 psi in bar."""


class StlMovingAvg(ArcCase):
    """math.moving_avg gives one average for each sample of a channel.

    - A count window averages the samples so far, then the last samples only.
    - A duration window drops the samples that the stamp of the current one left behind.
    - The average of a channel in psi reaches a channel in bar in bar.
    """

    arc_name_prefix = "ArcStlMovingAvg"
    start_cmd_channel = "start_stl_moving_avg_cmd"

    def setup(self) -> None:
        tag = random_name()
        self.input = f"moving_avg_in_{tag}"
        self.expected = {
            f"moving_avg_count_out_{tag}": [1.0, 1.5, 3.0, 6.0, 12.0],
            f"moving_avg_duration_out_{tag}": [1.0, 1.5, 4.0, 10.0, 15.0],
        }
        count_out, duration_out = self.expected
        self.psi = f"moving_avg_psi_{tag}"
        self.bar = f"moving_avg_bar_{tag}"
        self.arc_source = f"""
import math
{self.input} -> math.moving_avg(count=3) -> {count_out}
{self.input} -> math.moving_avg(duration=2s) -> {duration_out}
{self.psi} -> math.moving_avg(count=2) -> {self.bar}
"""
        self.subscribe_channels = [*self.expected, self.bar]
        create_channel(self.client, self.input, data_type=sy.DataType.FLOAT64)
        create_channels(
            self.client, [(name, sy.DataType.FLOAT64) for name in self.expected]
        )
        self.client.channels.create(
            [
                sy.Channel(
                    name=name, data_type=sy.DataType.FLOAT64, virtual=True, unit=unit
                )
                for name, unit in ((self.psi, "psi"), (self.bar, "bar"))
            ]
        )
        super().setup()

    def _verify_output(self, channel: str, since: sy.Timestamp) -> None:
        want = self.expected[channel]
        got: list[float] = []

        def stored() -> bool | None:
            nonlocal got
            frame = self.client.read(sy.TimeRange(since, sy.Timestamp.MAX), [channel])
            got = frame[channel].to_numpy().tolist()
            return len(got) >= len(want) or None

        sy.poll(stored, timeout=10 * SECOND, interval=0.05)
        if len(got) != len(want) or any(
            abs(g - w) > 1e-9 for g, w in zip(got, want, strict=True)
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
        for channel in self.expected:
            self.log(f"=== {channel} ===")
            self._verify_output(channel, since)
        self.log("Writing 100 psi")
        self.writer.write(self.psi, 100.0)
        self.wait_for_near(self.bar, BAR, tolerance=1e-9)
