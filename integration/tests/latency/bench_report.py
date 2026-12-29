#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections import deque

import numpy as np

import synnax as sy
from tests.latency.latency import Latency


class BenchReport(Latency):
    def setup(self) -> None:
        super().setup()
        self.set_manual_timeout(10)

        self.report_client = self.synnax_connection.create_client()

        self.subscribe(["bench_state", "bench_command"])

        self.loop_start = sy.Timestamp.now()

    def run(self) -> None:
        """
        Run the test case.
        """

        cycles: int = 0
        times: deque[sy.TimeSpan] = deque()
        loop_start: sy.Timestamp = sy.Timestamp.now()
        state_channel: str = "bench_state"
        cmd_channel: str = "bench_command"
        bench_time: sy.TimeSpan = sy.TimeSpan.SECOND * 3

        with self.report_client.open_streamer(state_channel) as stream:
            with self.report_client.open_writer(
                sy.Timestamp.now(), cmd_channel
            ) as writer:
                while sy.Timestamp.since(loop_start) < bench_time:
                    start = sy.Timestamp.now()
                    writer.write(cmd_channel, True)
                    stream.read()
                    times.append(sy.Timestamp.since(start))
                    cycles += 1

        self.log(f"Cycles/second: {cycles / bench_time.seconds:.2f}")

        times_ms = [float(t.microseconds) / 1000 for t in times]

        peak_to_peak_jitter = max(times_ms) - min(times_ms)

        # Calculate average jitter (mean deviation between consecutive samples)
        consecutive_differences = np.abs(np.diff(times_ms))
        average_jitter = np.mean(consecutive_differences)

        p90 = np.percentile(times_ms, 90)
        p95 = np.percentile(times_ms, 95)
        p99 = np.percentile(times_ms, 99)

        # Two to four times the worst nightly CI values on the Ubuntu and Windows bots.
        limits_ms = {
            "p90": (float(p90), 2),
            "p95": (float(p95), 2.5),
            "p99": (float(p99), 3),
            "peak_to_peak_jitter": (float(peak_to_peak_jitter), 5),
            "average_jitter": (float(average_jitter), 0.5),
        }
        exceeded: list[str] = []
        for metric, (value, limit) in limits_ms.items():
            self.log(f"{metric}: {value:.2f}ms")
            self.metrics[f"{metric}_ms"] = value
            if value > limit:
                exceeded.append(f"{metric} {value:.2f}ms is greater than {limit}ms")
        if len(exceeded) > 0:
            self.fail("; ".join(exceeded))
