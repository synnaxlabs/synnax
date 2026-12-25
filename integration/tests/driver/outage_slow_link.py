#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import threading

import numpy as np

import synnax as sy
from framework import wait
from framework.proxy import SeverableProxy
from framework.utils import create_channel, hold
from tests.driver.outage_case import (
    Fault,
    OutageCase,
    eventually,
    hold_outage,
)
from tests.driver.outage_counter import (
    PERIOD,
    STATUS_TIMEOUT,
    CounterCase,
    check_run,
)
from tests.driver.outage_restart import OutageRestartStall
from tests.driver.task import is_running

COUNTER = "outage_slow_counter"
LENGTH = 30 * sy.TimeSpan.SECOND
# The time that the live data runs after the outage, which covers the catch-up.
AFTER = 15 * sy.TimeSpan.SECOND
DRAIN_TIMEOUT = 1 * sy.TimeSpan.MINUTE


class _SlowLink(OutageCase):
    """The Driver reaches its Core over a link with a long round trip."""

    round_trip: sy.TimeSpan
    fault = Fault.RESET

    def prepare_link(self, proxy: SeverableProxy) -> None:
        proxy.delay(self.round_trip)


class _OutageSlowLink(_SlowLink, CounterCase):
    """An Arc counts through a reset of a slow link. Its counts reach the Core, and live
    data keeps flowing during the catch-up."""

    def _watch_live(self, stop: threading.Event, lags: list[tuple[int, float]]) -> None:
        # Replayed frames do not reach streamers, so each frame here is live.
        with self._connection.create_client().open_streamer([COUNTER]) as streamer:
            while not stop.is_set():
                frame = streamer.read(timeout=0.2)
                if frame is None or COUNTER not in frame:
                    continue
                now = int(sy.Timestamp.now())
                sent = int(frame.time(COUNTER).to_numpy()[0])
                lags.append((now, (now - sent) / 1e6))

    def run(self) -> None:
        assert self._proxy is not None
        start = sy.Timestamp.now()
        self.start_counter(COUNTER)
        stop = threading.Event()
        lags: list[tuple[int, float]] = []
        live = threading.Thread(target=self._watch_live, args=(stop, lags))
        live.start()
        hold(3, reason="the live lag before the outage")
        outage = hold_outage(
            self.fault, LENGTH, cut=self._proxy.sever, join=self._proxy.restore
        )
        window = sy.TimeRange(outage.start, outage.end)
        # The counts of the outage that the Core holds at each time.
        held: list[tuple[int, int]] = []
        while sy.Timestamp.now() - outage.end < AFTER:
            times, _ = self.read_counts(COUNTER, window)
            held.append((int(sy.Timestamp.now()), len(times)))
            hold(0.02, reason="the next look at the catch-up")
        stop.set()
        live.join()
        end = sy.Timestamp.now() - 2 * sy.TimeSpan.SECOND

        missing = 0

        def check() -> None:
            nonlocal missing
            times, counts = self.read_counts(COUNTER, sy.TimeRange(start, end))
            missing = check_run(COUNTER, times, counts, outage=outage)

        eventually(check, DRAIN_TIMEOUT)
        total = held[-1][1]
        base = held[0][1]
        first = next(t for t, n in held if n > base)
        last = next(t for t, n in held if n == total)
        rel = int(outage.end)
        (self.results_dir / "lags.csv").write_text(
            "".join(f"{(t - rel) / 1e6:.0f},{lag:.0f}\n" for t, lag in lags)
        )
        (self.results_dir / "held.csv").write_text(
            "".join(f"{(t - rel) / 1e6:.0f},{n}\n" for t, n in held)
        )
        before = [lag for t, lag in lags if t < outage.start]
        after = [lag for t, lag in lags if t > outage.end]
        self.log(
            f"round trip {self.round_trip}: missing {missing}, replayed "
            f"{total - base} counts in {(last - first) / 1e9:.2f} s, first at "
            f"{(first - int(outage.end)) / 1e9:.2f} s after the link came back; live "
            f"lag before: median {np.median(before):.0f} ms, max {max(before):.0f} "
            f"ms; after: median {np.median(after):.0f} ms, max {max(after):.0f} ms"
        )
        self.check_spool_delivered()


class OutageSlowLink100(_OutageSlowLink):
    round_trip = 100 * sy.TimeSpan.MILLISECOND


class OutageSlowLink300(_OutageSlowLink):
    round_trip = 300 * sy.TimeSpan.MILLISECOND


class _ArcStartCut(_SlowLink, CounterCase):
    """The link resets at several times after an Arc gets its start command, so some
    resets hit the open of its writer. The Arc counts from 1, and each count reaches the
    Core."""

    def run(self) -> None:
        assert self._proxy is not None
        for i, cut in enumerate((12, 13, 14, 16)):
            self._run_once(
                f"outage_start_{i}", sy.TimeSpan(int(cut * int(self.round_trip)))
            )

    def _run_once(self, name: str, cut: sy.TimeSpan) -> None:
        assert self._proxy is not None
        create_channel(self.core, name, data_type=sy.DataType.INT64)
        source = f"""
func tick() {{
    count i64 $= 0
    count = count + 1
    {name} = count
}}

interval({PERIOD.milliseconds_int}ms) -> tick()
"""
        arc = self.core.arcs.create(name=name, text=sy.Text(raw=source), mode="text")
        task = self.core.arcs.update_task(arc.key, rack=self.rack.key)
        assert task is not None
        hold(2, reason="the Driver configures the Arc")
        start = sy.Timestamp.now()
        task.execute_command("start")
        hold(cut, reason="the time of the reset after the start")
        outage = hold_outage(
            self.fault,
            5 * sy.TimeSpan.SECOND,
            cut=self._proxy.sever,
            join=self._proxy.restore,
        )
        try:
            wait.task(self.core, task.key, is_running, since=start, timeout=12)
        except TimeoutError:
            status = self.core.tasks.retrieve(task.key, include_status=True).status
            self.log(f"cut at {cut}: the Arc did not run: {status}")
            return
        hold(4, reason="live counts after the outage")
        end = sy.Timestamp.now() - 1 * sy.TimeSpan.SECOND
        found: tuple[np.ndarray, np.ndarray] | None = None

        def check() -> None:
            nonlocal found
            times, counts = self.read_counts(name, sy.TimeRange(start, end))
            found = times, counts
            if len(counts) == 0:
                raise AssertionError(f"{name} has no counts")
            if counts[0] != 1:
                raise AssertionError(f"{name} starts at {counts[0]}, not 1")
            check_run(name, times, counts, outage=outage)
            last = sy.Timestamp(int(times[-1]))
            if last < end - 500 * sy.TimeSpan.MILLISECOND:
                raise AssertionError(f"{name} ends at {last}, before {end}")

        try:
            eventually(check, 20 * sy.TimeSpan.SECOND)
        finally:
            if found is not None and len(found[0]) > 0:
                times, counts = found
                early = len(counts)
                hold(8, reason="the rest of the backlog")
                times, counts = self.read_counts(name, sy.TimeRange(start, end))
                steps = np.diff(counts)
                skips = [
                    (int(counts[j]), int(steps[j]) - 1)
                    for j in np.flatnonzero(steps != 1)
                ]
                self.log(f"held {early} at the check; skips after 8 s: {skips}")
                self.log(
                    f"cut at {cut}: first count {counts[0]} at "
                    f"{(int(times[0]) - int(start)) / 1e6:.0f} ms, last {counts[-1]}, "
                    f"held {len(counts)}"
                )
        task.execute_command("stop")


class ArcStartCut100(_ArcStartCut):
    round_trip = 100 * sy.TimeSpan.MILLISECOND


class ArcStartCut300(_ArcStartCut):
    round_trip = 300 * sy.TimeSpan.MILLISECOND


class OutageRestartSlow300(_SlowLink, OutageRestartStall):
    round_trip = 300 * sy.TimeSpan.MILLISECOND
    fault = Fault.STALL
