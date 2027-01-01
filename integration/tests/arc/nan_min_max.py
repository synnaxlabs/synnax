#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


"""Prints what math.min and math.max give for NaN. It asserts no rule. Not for merge."""

import synnax as sy
from framework.utils import create_channel, create_virtual_channels
from tests.arc.arc import ArcCase

NAN = float("nan")

# Each scenario has its own channels, so each starts with an empty reduction. The far
# value is 1 for min and 9 for max.
SCENARIOS: dict[str, tuple[int, list[list[float | str]]]] = {
    "one_batch": (0, [[5], [NAN, "far"]]),
    "two_batches": (0, [[5], [NAN], ["far"]]),
    "nan_last": (0, [[5], ["far", NAN]]),
    "first_nan": (0, [[NAN], [5], ["far"]]),
    "first_nan_batch": (0, [[NAN, 5, "far"]]),
    "window_batch": (3, [[4, 5, 6], [NAN, 5, "far"], [4, 5, 6]]),
    "window_split": (3, [[4, 5, 6], [NAN], [5], ["far"], [4, 5, 6]]),
}
FAR = {"min": 1.0, "max": 9.0}
CHANNELS = [
    (op, name, f"nan_{op}_{name}_in", f"nan_{op}_{name}_out")
    for op in FAR
    for name in SCENARIOS
]


# 1,100,000 passes make 70.4 MB of series in one cycle. The Core stops at 64 MiB.
SERIES_SOURCE = """
func count_up() {n i64} f64 {
    a := [0.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.0]
    for i := range(n) {
        a = a + 1.0
    }
    return a[0]
}
mem_series_in -> count_up() -> mem_series_out
"""


def flow(op: str, name: str, source: str, sink: str) -> str:
    count = SCENARIOS[name][0]
    args = f"count={count}" if count else ""
    return f"{source} -> math.{op}({args}) -> {sink}"


class NanMinMax(ArcCase):
    """Print the output of math.min and math.max for each scenario."""

    arc_source = (
        "import math\n\n" + "\n".join(flow(*c) for c in CHANNELS) + SERIES_SOURCE
    )
    arc_name_prefix = "ArcNanMinMax"
    start_cmd_channel = "start_nan_min_max_cmd"
    subscribe_channels = [sink for *_, sink in CHANNELS]

    def setup(self) -> None:
        for *_, source, _ in CHANNELS:
            create_channel(self.client, source, data_type=sy.DataType.FLOAT64)
        create_virtual_channels(
            self.client, [(sink, sy.DataType.FLOAT64) for *_, sink in CHANNELS]
        )
        create_channel(self.client, "mem_series_in", data_type=sy.DataType.INT64)
        create_virtual_channels(self.client, [("mem_series_out", sy.DataType.FLOAT64)])
        super().setup()

    def verify_sequence_execution(self) -> None:
        for op, name, source, sink in CHANNELS:
            batches = [
                [FAR[op] if v == "far" else float(v) for v in batch]
                for batch in SCENARIOS[name][1]
            ]
            with (
                self.client.open_streamer(sink) as stream,
                self.client.open_writer(
                    sy.Timestamp.now(), source, enable_auto_commit=True
                ) as writer,
            ):
                for batch in batches:
                    now = sy.Timestamp.now()
                    writer.write(
                        {
                            "time": [
                                now + i * sy.TimeSpan.MICROSECOND
                                for i in range(len(batch))
                            ],
                            source: batch,
                        }
                    )
                    frame = stream.read(timeout=10)
                    got = None if frame is None else frame[sink].to_numpy().tolist()
                    self.log(
                        f"NANPROBE rack={self.rack.key} {op} {name} in={batch} out={got}"
                    )
        with (
            self.client.open_streamer("mem_series_out") as stream,
            self.client.open_writer(
                sy.Timestamp.now(), "mem_series_in", enable_auto_commit=True
            ) as writer,
        ):
            for n in (1_000, 1_100_000):
                writer.write({"time": sy.Timestamp.now(), "mem_series_in": n})
                frame = stream.read(timeout=10)
                got = None if frame is None else frame["mem_series_out"].to_numpy()
                self.log(f"SERIESPROBE rack={self.rack.key} passes={n} out={got}")
        self.fail("the probe is done: this failure prints the values above")
