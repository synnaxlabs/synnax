#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from framework.utils import create_indexed_pair, create_virtual_channels
from tests.arc.arc import ArcCase
from x import random_name

SECOND = sy.TimeSpan.SECOND
VALUES = [1.0, 2.0, 3.0]
# A virtual channel has no index, so its stamps come from its arrival at the runtime.
# The stamps the test reads must fall this close to the time of the write.
ARRIVAL_TOLERANCE = 5 * SECOND


class StlTimeOf(ArcCase):
    """time.of gives the stamps of a channel's samples.

    - The flow form writes the stamp of each sample of an indexed channel.
    - A function body writes the stamp of the sample that a read of the channel gives.
    - A virtual channel gives the stamps of its arrival.
    """

    arc_name_prefix = "ArcStlTimeOf"
    start_cmd_channel = "start_stl_time_of_cmd"

    def setup(self) -> None:
        tag = random_name()
        self.pressure = f"tof_pressure_{tag}"
        self.flow_out = f"tof_flow_out_{tag}"
        self.fn_out = f"tof_fn_out_{tag}"
        self.virtual = f"tof_virtual_{tag}"
        self.virtual_out = f"tof_virtual_out_{tag}"
        self.arc_source = f"""
import time
// ──────────────────────────── flow ───────────────────────────────
time.of({self.pressure}) -> {self.flow_out}
// ──────────────────────────── body ───────────────────────────────
func write_stamp() {{
    if {self.pressure} > 0.0 {{
        {self.fn_out} = time.of({self.pressure})
    }}
}}
{self.pressure} -> write_stamp()
// ─────────────────────────── virtual ─────────────────────────────
time.of({self.virtual}) -> {self.virtual_out}
"""
        self.subscribe_channels = [self.flow_out, self.fn_out, self.virtual_out]
        create_indexed_pair(self.client, self.pressure, data_type=sy.DataType.FLOAT64)
        for name in (self.flow_out, self.fn_out):
            create_indexed_pair(self.client, name, data_type=sy.DataType.TIMESTAMP)
        create_virtual_channels(
            self.client,
            [
                (self.virtual, sy.DataType.FLOAT64),
                (self.virtual_out, sy.DataType.TIMESTAMP),
            ],
        )
        super().setup()

    def _read_all(self, channel: str, since: sy.Timestamp) -> list[int]:
        frame = self.client.read(
            sy.TimeRange(since, sy.Timestamp.now() + SECOND), [channel]
        )
        return [int(v) for v in frame[channel].to_numpy().tolist()]

    def _verify_flow(self, since: sy.Timestamp, stamps: list[sy.Timestamp]) -> None:
        self.log("=== time.of [Flow] ===")
        self.wait_for_ge(self.flow_out, int(stamps[-1]))
        got = self._read_all(self.flow_out, since)
        want = [int(s) for s in stamps]
        if got != want:
            self.fail(f"{self.flow_out} holds {got}, expected pressure stamps {want}")

    def _verify_body(self, since: sy.Timestamp, stamps: list[sy.Timestamp]) -> None:
        self.log("=== time.of [WASM] ===")
        self.wait_for_ge(self.fn_out, int(stamps[-1]))
        got = self._read_all(self.fn_out, since)
        want = {int(s) for s in stamps}
        if not got or not set(got) <= want or got[-1] != int(stamps[-1]):
            self.fail(
                f"{self.fn_out} holds {got}, expected pressure stamps {sorted(want)} "
                f"that end with {int(stamps[-1])}"
            )

    def _verify_virtual(self) -> None:
        self.log("=== time.of [Virtual] ===")
        written = sy.Timestamp.now()
        self.writer.write(self.virtual, 1.0)
        self.wait_for_gt(self.virtual_out, int(written - ARRIVAL_TOLERANCE))
        stamp = sy.Timestamp(int(self.read_tlm(self.virtual_out, 0)))
        drift = abs(stamp - written)
        if drift > ARRIVAL_TOLERANCE:
            self.fail(
                f"{self.virtual_out} gave {stamp}, {drift} from the write at {written}"
            )

    def verify_sequence_execution(self) -> None:
        since = sy.Timestamp.now()
        # Stamps a minute ahead stay apart from the stamps that the runtime gives, and
        # never fall before the task started.
        start = since + 60 * SECOND
        stamps = [start + i * SECOND for i in range(len(VALUES))]
        with self.client.open_writer(
            start=stamps[0],
            channels=[f"{self.pressure}_time", self.pressure],
            enable_auto_commit=True,
        ) as w:
            w.write({f"{self.pressure}_time": stamps, self.pressure: VALUES})
        self._verify_flow(since, stamps)
        self._verify_body(since, stamps)
        self._verify_virtual()
