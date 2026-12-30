#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from framework.utils import create_virtual_channel
from tests.latency.latency import Latency


class BenchResponse(Latency):
    def setup(self) -> None:
        super().setup()
        self.set_manual_timeout(10)

        self.bench_client = self.synnax_connection.create_client()

        self.state_channel = "bench_state"
        self.cmd_channel = "bench_command"

        create_virtual_channel(
            self.bench_client, self.state_channel, data_type=sy.DataType.UINT16
        )

        create_virtual_channel(
            self.bench_client, self.cmd_channel, data_type=sy.DataType.UINT16
        )

    def run(self) -> None:
        """
        Run the test case.

        NOTE: This test intentionally avoids using self.should_continue because
        it calls loop.wait() which rate-limits. For latency benchmarking, we
        need a tight loop with no artificial delays.
        """

        state_channel: str = self.state_channel
        cmd_channel: str = self.cmd_channel

        timeout = (
            sy.TimeSpan.from_seconds(self._manual_timeout)
            if self._manual_timeout is not None
            else 10 * sy.TimeSpan.SECOND
        )
        start = sy.Timestamp.now()

        with self.bench_client.open_streamer(cmd_channel) as stream:
            with self.bench_client.open_writer(
                sy.Timestamp.now(), state_channel
            ) as writer:
                while sy.Timestamp.since(start) < timeout and not self._should_stop:
                    frame = stream.read(timeout=3)
                    if frame is not None:
                        writer.write(state_channel, frame[cmd_channel].to_numpy())
