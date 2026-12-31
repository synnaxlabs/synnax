#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import numpy as np
from examples.modbus import ModbusSim
from examples.modbus.server import STRING_START

import synnax as sy
from framework import wait
from framework.proxy import SeverableProxy
from tests.driver.outage_case import (
    Fault,
    ModbusOutageCase,
    Outage,
    eventually,
    hold_outage,
)
from tests.driver.outage_counter import SPACING, STATUS_TIMEOUT, CounterCase
from tests.driver.task import is_stopped

ROUND_TRIP = 300 * sy.TimeSpan.MILLISECOND
# The time after the outage in which the Driver reconnects and sends all of it. A replay
# that sends one frame per round trip takes 15 minutes.
CATCH_UP_TIMEOUT = 1 * sy.TimeSpan.MINUTE
# The live data after the outage that must reach the Core too.
AFTER_SAMPLES = 200
CHANNEL_COUNT = 20
TEXT_CHANNEL_COUNT = 4
# The time after the outage in which a task with all these channels sends live data
# again. It takes 45 s when the Driver reads the stored samples of each channel alone,
# and more than 70 s when it reads the text channels one sample at a time.
LIVE_TIMEOUT = 25 * sy.TimeSpan.SECOND


class _SlowLink(CounterCase):
    """An Arc counts through a reset of a link with a long round trip. Each count
    reaches the Core."""

    fault = Fault.RESET

    def prepare_link(self, proxy: SeverableProxy) -> None:
        proxy.delay(ROUND_TRIP)

    def _reset(self, length: sy.TimeSpan) -> Outage:
        assert self._proxy is not None
        return hold_outage(
            self.fault, length, cut=self._proxy.sever, join=self._proxy.restore
        )

    def _check_counts(
        self, channel: str, start: sy.Timestamp, outage: Outage
    ) -> np.ndarray:
        """Waits until the Core holds each count of channel from start until after
        outage, and returns them."""
        wait.samples(
            self.core,
            channel,
            AFTER_SAMPLES,
            since=outage.end,
            timeout=CATCH_UP_TIMEOUT,
        )
        end = sy.Timestamp.now()
        counts = np.array([], dtype=np.int64)

        def check() -> None:
            nonlocal counts
            times, counts = self.read_counts(channel, sy.TimeRange(start, end))
            skips = np.flatnonzero(np.diff(counts) != 1)
            if len(skips) > 0:
                raise AssertionError(
                    f"{channel} skips or repeats after the counts "
                    f"{counts[skips].tolist()}"
                )
            if (last := sy.Timestamp(int(times[-1]))) < end - SPACING - ROUND_TRIP:
                raise AssertionError(f"{channel} ends at {last}, before {end}")

        left = CATCH_UP_TIMEOUT - (sy.Timestamp.now() - outage.end)
        eventually(check, max(left, sy.TimeSpan(0)))
        self.log(
            f"The Core held {len(counts)} counts {sy.Timestamp.now() - outage.end} "
            "after the outage"
        )
        return counts


class OutageSlowLink(_SlowLink):
    """The Driver replays an outage in much less time than one round trip per frame."""

    def run(self) -> None:
        channel = "outage_slow_link"
        start = sy.Timestamp.now()
        self.start_counter(channel)
        outage = self._reset(30 * sy.TimeSpan.SECOND)
        self._check_counts(channel, start, outage)
        self.check_spool_delivered()


class OutageArcStart(_SlowLink):
    """The link resets while an Arc that starts opens its writer. The Arc runs through
    the outage, and the Core gets its counts from the first one."""

    def run(self) -> None:
        channel = "outage_arc_start"
        task = self.start_counter(channel)
        stopping = sy.Timestamp.now()
        task.execute_command("stop")
        wait.task(
            self.core, task.key, is_stopped, since=stopping, timeout=STATUS_TIMEOUT
        )

        assert self._driver is not None
        driver = self._driver
        logged = len(driver.log())
        start = sy.Timestamp.now()
        task.execute_command("start")
        # The Arc then opens its writer, which takes at least one round trip.
        if not sy.poll(
            lambda: b"executing command start" in driver.log()[logged:] or None,
            timeout=STATUS_TIMEOUT,
            interval=0.01,
        ):
            self.fail("The Driver did not get the start command")
        outage = self._reset(5 * sy.TimeSpan.SECOND)
        counts = self._check_counts(channel, start, outage)
        if counts[0] != 1:
            self.fail(f"The first count is {counts[0]}, not 1")
        self.check_spool_delivered()


class OutageManyChannels(ModbusOutageCase):
    """The link of a Modbus read task with many channels resets. Its live values come
    back soon after, as the Driver asks the Core once for the samples that it holds, and
    each channel keeps every sample."""

    fault = Fault.RESET

    def prepare_link(self, proxy: SeverableProxy) -> None:
        proxy.delay(ROUND_TRIP)

    def run(self) -> None:
        names = [f"outage_many_{i}" for i in range(CHANNEL_COUNT)]
        channels = [
            self.core.channels.create(name=name, data_type=sy.DataType.UINT8)
            for name in names
        ]
        texts = [
            self.core.channels.create(
                name=f"outage_many_text_{i}", data_type=sy.DataType.STRING
            )
            for i in range(TEXT_CHANNEL_COUNT)
        ]
        names.extend(text.handle for text in texts)
        device = self.core.modbus.servers.create(
            ModbusSim.create_server(self.core, self.rack.key)
        )
        task = self.core.tasks.configure(
            sy.modbus.ReadTask(
                name="outage_many_channels",
                device=device.key,
                sample_rate=50 * sy.Rate.HZ,
                stream_rate=25 * sy.Rate.HZ,
                channels=[
                    sy.modbus.InputRegisterReadChannel(
                        channel=channel.key, address=0, data_type=sy.DataType.UINT8
                    )
                    for channel in channels
                ]
                + [
                    sy.modbus.InputRegisterStringReadChannel(
                        channel=text.key, address=STRING_START, length=6
                    )
                    for text in texts
                ],
            )
        )
        start = sy.Timestamp.now()
        # The Driver can still be starting, and holds the command until it is done.
        task.start(timeout=STATUS_TIMEOUT)
        wait.samples(self.core, names[-1], 100, since=start, timeout=STATUS_TIMEOUT)
        assert self._proxy is not None
        outage = hold_outage(
            self.fault,
            10 * sy.TimeSpan.SECOND,
            cut=self._proxy.sever,
            join=self._proxy.restore,
        )
        wait.samples(self.core, names[-1], 1, since=outage.end, timeout=LIVE_TIMEOUT)
        self.log(f"Live values came back {sy.Timestamp.now() - outage.end} after it")
        window = sy.TimeRange(start, sy.Timestamp.now())

        def check() -> None:
            frame = self.core.read(window, names)
            for name in names:
                diffs = np.diff(frame.time(name).to_numpy().astype(np.int64))
                if (longest := sy.TimeSpan(int(diffs.max()))) > SPACING:
                    raise AssertionError(f"{name} has a gap of {longest}")

        eventually(check, CATCH_UP_TIMEOUT)
        self.check_spool_delivered()
