#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from collections.abc import Callable
from pathlib import Path

import numpy as np

import synnax as sy
from framework import wait
from framework.utils import create_channel
from framework.volume import Volume
from tests.driver.outage_case import Fault, OutageCase
from tests.driver.outage_counter import (
    PERIOD,
    SPACING,
    STATUS_TIMEOUT,
    WARM_UP_SAMPLES,
)
from tests.driver.task import is_running

COUNTER = "outage_disk_full"
# Cesium writes each log file of 64 MiB whole before use, and keeps up to three.
VOLUME_SIZE = 256 << 20
# The task takes no samples for this long after the warm up. The link drops in this
# time, so the drop loses no sample on its way to the Core.
PAUSE = 5 * sy.TimeSpan.SECOND
# The bytes of a count in a segment file of Cesium, and in the spool.
COUNT_SIZE = 8
SPOOL_TIMEOUT = 1 * sy.TimeSpan.MINUTE
# The failed drains to wait for. The second shows that the first one kept the samples.
RETRIES = 2
DRAIN_TIMEOUT = 2 * sy.TimeSpan.MINUTE
_DRAIN_REFUSED = re.compile(rb"\[spool\.drainer\] retry .*no space left on device")

SOURCE = f"""
func tick() {{
    ticks i64 $= 0
    count i64 $= 0
    ticks = ticks + 1
    if ticks <= {WARM_UP_SAMPLES} or ticks > {WARM_UP_SAMPLES + PAUSE // PERIOD} {{
        count = count + 1
        {COUNTER} = count
    }}
}}

interval({PERIOD.milliseconds_int}ms) -> tick()
"""


def last_count(spool: bytes) -> int:
    """Returns the last count in the bytes of a spool, or the last of the warm up."""
    last = WARM_UP_SAMPLES
    while True:
        # The tag of the samples is a line feed, and their size follows it. The size
        # and a low count can look like a high count.
        count = re.escape((last + 1).to_bytes(COUNT_SIZE, "little"))
        if re.search(rb"(?<!\n)" + count, spool) is None:
            return last
        last += 1


def check_counts(
    times: np.ndarray,
    counts: np.ndarray,
    *,
    last: int,
    cut: sy.Timestamp,
    stopping: sy.Timestamp,
) -> None:
    """Checks that counts holds each count from 1 to last, the last one in the spool,
    once and in order.

    :param cut: When the link dropped, before the first spooled count.
    :param stopping: When the Driver began to stop, after which it can still count.
    :raises AssertionError: If the counts break the rule.
    """
    wrong = np.flatnonzero(counts != np.arange(1, len(counts) + 1))
    if len(wrong) > 0:
        i = int(wrong[0])
        raise AssertionError(f"{COUNTER} has {counts[i]} in place of {i + 1}")
    if len(counts) != last:
        raise AssertionError(
            f"The Core has {len(counts)} counts, and the spool had {last}"
        )
    if (np.diff(times) <= 0).any():
        raise AssertionError(f"The times of {COUNTER} repeat or go back")
    first = sy.Timestamp(int(times[WARM_UP_SAMPLES]))
    if first <= cut:
        raise AssertionError(
            f"The task counted again at {first}, before the cut at {cut}"
        )
    end = sy.Timestamp(int(times[-1]))
    if end < stopping - SPACING:
        raise AssertionError(
            f"{COUNTER} ends at {end}, before the stop of the Driver at {stopping}"
        )


class OutageDiskFull(OutageCase):
    """The Core comes back from an outage with its sample disk full, so it refuses the
    drain of the spool. Once the disk has space, the Core gets each count one time.

    The Driver restarts in the outage and the task does not, so the drainer of the
    spool sends the counts, not the task."""

    fault = Fault.RESET

    _volume: Volume | None = None

    def samples_dir(self) -> Path | None:
        self._volume = Volume(VOLUME_SIZE)
        return self._volume.path

    def setup(self) -> None:
        if not Volume.available():
            self.skip("A small volume needs macOS, or Linux with sudo and no password")
        super().setup()

    def run(self) -> None:
        core, driver, proxy, volume = (
            self._core,
            self._driver,
            self._proxy,
            self._volume,
        )
        assert core is not None and driver is not None
        assert proxy is not None and volume is not None
        start = self._start_task()

        proxy.sever()
        cut = sy.Timestamp.now()
        core.stop()
        self._wait(
            lambda: self._last_spooled() * COUNT_SIZE > self._block_end(),
            SPOOL_TIMEOUT,
            "the Driver did not spool the counts",
        )
        stopping = sy.Timestamp.now()
        if not driver.restart():
            self.fail("The Driver did not stop in time")

        volume.fill()
        core.start()
        # The start can free space.
        volume.fill()
        last = self._last_spooled()
        if last * COUNT_SIZE <= self._block_end():
            self.fail(f"The full disk still has room for all {last} counts")
        proxy.restore()
        self._wait(
            lambda: self._refused_drains() >= RETRIES,
            DRAIN_TIMEOUT,
            "no drain failed on the full disk",
        )
        if not driver.spool():
            self.fail("The Driver removed the counts that the Core refused")
        self.log(f"The Core refused {self._refused_drains()} drains")

        volume.free()
        self._wait(
            lambda: not driver.spool(),
            DRAIN_TIMEOUT,
            "the drain did not end after the disk had space",
        )
        # The counts of the warm up are in the spool and in the Core, so the Core
        # refuses them, but none is lost.
        self.check_spool_delivered()
        self.core = self._connection.create_client()
        frame = self.core.read(sy.TimeRange(start, sy.Timestamp.now()), [COUNTER])
        check_counts(
            frame.time(COUNTER).to_numpy().astype(np.int64),
            frame[COUNTER].to_numpy().astype(np.int64),
            last=last,
            cut=cut,
            stopping=stopping,
        )
        self.log(f"The Core has {last - WARM_UP_SAMPLES} spooled counts")

    def _start_task(self) -> sy.Timestamp:
        """Starts the task and waits for its warm up counts. Returns its start."""
        create_channel(self.core, COUNTER, data_type=sy.DataType.INT64)
        arc = self.core.arcs.create(name=COUNTER, text=sy.Text(raw=SOURCE), mode="text")
        task = self.core.arcs.update_task(arc.key, rack=self.rack.key)
        assert task is not None
        start = sy.Timestamp.now()
        task.execute_command("start")
        wait.task(self.core, task.key, is_running, since=start, timeout=STATUS_TIMEOUT)
        wait.samples(
            self.core, COUNTER, WARM_UP_SAMPLES, since=start, timeout=STATUS_TIMEOUT
        )
        return start

    def _last_spooled(self) -> int:
        assert self._driver is not None
        return last_count(self._driver.spool())

    def _block_end(self) -> int:
        """Returns the size that a segment file can reach on the full disk. The Core
        appends to the file of the warm up, whose last block has room."""
        assert self._volume is not None
        files = [path.stat() for path in self._volume.path.rglob("*.seg")]
        return max(file.st_blocks * 512 for file in files)

    def _refused_drains(self) -> int:
        log = (self.results_dir / "driver.log").read_bytes()
        return len(_DRAIN_REFUSED.findall(log))

    def _wait(
        self, passed: Callable[[], bool], timeout: sy.TimeSpan, failure: str
    ) -> None:
        if sy.poll(lambda: passed() or None, timeout=timeout) is None:
            self.fail(failure)

    def teardown(self) -> None:
        try:
            super().teardown()
        finally:
            if self._volume is not None:
                with self._try_to("remove the volume"):
                    self._volume.close()
