#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""EtherCAT read tasks at high sample rates on the Dewesoft bus of the HITL station."""

from datetime import UTC

import numpy as np

import synnax as sy
from framework.test_case import TestCase
from tests.driver.task import StatusWatch, delete_channels, status_text
from tests.hitl.ethercat import START_TIMEOUT, STGS, create_read_task, prepare_bus
from tests.hitl.host_load import HostLoad


class _Read(TestCase):
    """Runs a read task on a 6xSTG for DURATION, and checks that it shows no warning and
    misses fewer than MAX_MISSING samples."""

    task_name: str
    SAMPLE_RATE: sy.Rate
    DURATION: sy.TimeSpan
    MAX_MISSING: int
    tsk: sy.ethercat.ReadTask | None = None

    def setup(self) -> None:
        slaves = prepare_bus(self)
        self.tsk = create_read_task(
            self.client,
            [slaves[STGS[0]]],
            name=self.task_name,
            sample_rate=self.SAMPLE_RATE,
            stream_rate=25 * sy.Rate.HZ,
        )
        self.client.tasks.configure(self.tsk)

    def teardown(self) -> None:
        if self.tsk is not None:
            with self._try_to(f"delete task {self.tsk.name}"):
                self.client.tasks.delete(self.tsk.key)
            with self._try_to("delete the task channels"):
                delete_channels(
                    self.client, [ch.channel for ch in self.tsk.config.channels]
                )
        super().teardown()

    def read(self) -> tuple[list[sy.task.Status], int, str]:
        """Returns the statuses of the task while it runs, the number of samples that
        it misses, and a report of the gaps between samples and of the load of the
        host."""
        assert self.tsk is not None
        with StatusWatch(self.client, [self.tsk.key]) as watch:
            with self.tsk.run(timeout=START_TIMEOUT):
                load = HostLoad()
                start = sy.Timestamp.now()
                watch.collect(self.DURATION)
                end = sy.Timestamp.now()
                busy = load.report()
        first = self.client.channels.retrieve(self.tsk.config.channels[0].channel)
        index = self.client.channels.retrieve(first.index)
        times = index.read(sy.TimeRange(start, end)).to_numpy()
        if len(times) < 2:
            self.fail(f"Expected task {self.tsk.name} to read data")
        period = int(self.SAMPLE_RATE.period)
        expected = round(int(times[-1] - times[0]) / period) + 1
        missing = expected - len(times)
        gaps = Gaps(times, period)
        report = f"Read {len(times)} of {expected} samples. {gaps} {busy}"
        self.log(report)
        self.metrics["missing_samples"] = missing
        self.metrics["longest_gap_ms"] = int(gaps.diffs.max()) / 1e6
        self.metrics["gaps_over_2_periods"] = gaps.over_two
        return watch.seen, missing, report

    def run(self) -> None:
        statuses, missing, report = self.read()
        for status in statuses:
            if status.variant in ("warning", "error"):
                self.fail(f"Expected no warning, but got {status_text(status)}")
        if missing >= self.MAX_MISSING:
            self.fail(
                f"Expected fewer than {self.MAX_MISSING} missing samples, but missed "
                f"{missing}. {report}"
            )


MAX_LISTED_GAPS = 40
"""The most gaps that a report lists one by one."""


class Gaps:
    """The gaps between the sample times of a read."""

    def __init__(self, times: np.ndarray, period: int) -> None:
        self.times = times
        self.diffs = np.diff(times)
        self.missed = np.rint(self.diffs / period).astype(np.int64) - 1
        self.over_two = int(np.sum(self.missed > 1))
        """The number of gaps over 2 periods, which miss 2 or more samples."""

    def _at(self, i: int) -> str:
        utc = sy.Timestamp(int(self.times[i])).datetime(UTC)
        return utc.strftime("%H:%M:%S.%f")[:-3]

    def __str__(self) -> str:
        """Returns the longest gap and when it happened, the number of gaps over 2
        periods, and the UTC time and missed samples of each gap that misses one."""
        longest = int(self.diffs.argmax())
        late = np.flatnonzero(self.missed > 0)
        listed = ", ".join(
            f"{self._at(i)} ({self.missed[i]})" for i in late[:MAX_LISTED_GAPS]
        )
        if len(late) > MAX_LISTED_GAPS:
            listed += ", ..."
        since = sy.TimeSpan(int(self.times[longest] - self.times[0]))
        return (
            f"The longest gap was {sy.TimeSpan(int(self.diffs[longest]))}, from "
            f"{self._at(longest)} UTC, {since} after the first sample. {len(late)} "
            f"gaps missed samples, and {self.over_two} of them were over 2 periods. "
            f"The gaps (UTC, missed samples): {listed or 'none'}."
        )


class EtherCATSamplesAt1kHz(_Read):
    """Checks that a read task keeps up at 1 kHz."""

    task_name = "HITL EtherCAT Samples at 1 kHz"
    SAMPLE_RATE = 1 * sy.Rate.KHZ
    DURATION = 30 * sy.TimeSpan.SECOND
    MAX_MISSING = 20
    """The station measures 1 to 3 missing samples in 30 s, and about 200 when the
    Driver drops each late frame."""


class EtherCATSamplesAt500Hz(_Read):
    """Checks that a read task keeps up at 500 Hz for 3 minutes."""

    task_name = "HITL EtherCAT Samples"
    SAMPLE_RATE = 500 * sy.Rate.HZ
    DURATION = 3 * sy.TimeSpan.MINUTE
    MAX_MISSING = 10
    """The station measures 3 missing samples in 3 minutes."""
