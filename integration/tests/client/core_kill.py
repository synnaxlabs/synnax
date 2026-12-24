#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from concurrent.futures import ThreadPoolExecutor

import numpy as np

import synnax as sy
from framework import cores
from framework.test_case import TestCase

CHANNELS = ["core_kill_pressure", "core_kill_temperature"]
WRITE_SIZE = 50
KILL_AFTER = 100 * WRITE_SIZE
SPACING = sy.TimeSpan.MILLISECOND
WRITE_TIMEOUT = 60 * sy.TimeSpan.SECOND


class CoreKill(TestCase):
    """A Core that is killed in the middle of writes starts again with each sample whose
    commit it acknowledged, at the same time and with the same value (SY-6579).

    The test runs a Core of its own, so the shared Core is never killed."""

    _core: cores.Process | None = None
    _acknowledged = 0

    def setup(self) -> None:
        if self.options.core_binary is None:
            self.skip("needs --core-binary")
        self.set_manual_timeout(240)
        self._core = cores.start_isolated(
            binary=self.options.core_binary,
            login=self.synnax_connection,
            log_path=self.results_dir / "core.log",
        )

    def run(self) -> None:
        assert self._core is not None
        connection = self._core.core.connection
        client = connection.create_client()
        for name in CHANNELS:
            client.channels.create(name=name, data_type="float64")
        start = sy.Timestamp.now()
        writer = client.open_writer(start, CHANNELS, enable_auto_commit=False)
        with ThreadPoolExecutor(max_workers=1) as pool:
            writes = pool.submit(self._write, writer, start)
            sy.poll(
                lambda: writes.done() or self._acknowledged >= KILL_AFTER or None,
                timeout=WRITE_TIMEOUT,
                interval=0.01,
            )
            early = writes.exception() if writes.done() else None
            acknowledged = self._acknowledged
            self._core.kill()
            stopped = writes.exception()
        if early is not None or acknowledged < KILL_AFTER:
            self.fail(f"{acknowledged} samples acknowledged before the kill: {early}")
        self.log(f"Killed after {self._acknowledged} samples, writer ended: {stopped}")

        self._core.start()
        self._verify(connection.create_client(), start)

    def _write(self, writer: sy.Writer, start: sy.Timestamp) -> None:
        """Writes and commits until the Core is gone."""
        while True:
            first = self._acknowledged
            samples = np.arange(first, first + WRITE_SIZE)
            times = int(start) + samples * int(SPACING)
            writer.write({"time": times, CHANNELS[0]: samples, CHANNELS[1]: -samples})
            if not writer.commit_result().authorized:
                raise AssertionError("the Core refused a commit")
            self._acknowledged += WRITE_SIZE

    def _verify(self, client: sy.Synnax, start: sy.Timestamp) -> None:
        """Fails unless each channel holds the acknowledged samples. The Core can also
        hold the write whose commit it did not answer."""
        frame = client.read(sy.TimeRange(start, sy.Timestamp.MAX), CHANNELS)
        for name, sign in zip(CHANNELS, (1, -1), strict=True):
            values = frame[name].to_numpy()
            times = frame.time(name).to_numpy().astype(np.int64)
            self.log(f"{name} holds {len(values)} samples")
            if len(values) < self._acknowledged:
                self.fail(
                    f"{name} holds {len(values)} of {self._acknowledged} "
                    "acknowledged samples"
                )
            samples = np.arange(len(values))
            np.testing.assert_array_equal(values, sign * samples, name)
            np.testing.assert_array_equal(
                times, int(start) + samples * int(SPACING), f"time of {name}"
            )

    def teardown(self) -> None:
        try:
            if self._core is not None:
                with self._try_to("stop the Core"):
                    cores.stop([self._core])
        finally:
            super().teardown()
