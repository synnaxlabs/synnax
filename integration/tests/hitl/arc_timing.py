#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The timing of Arc timers and sequence waits on the Drivers of the HITL station."""

import contextlib
import os
import subprocess
import sys
from collections.abc import Callable, Iterator
from dataclasses import dataclass
from functools import partial

import numpy as np

import synnax as sy
from framework.utils import create_channel
from synnax.arc.task import Performance
from tests.arc.arc import ArcCase
from tests.arc.wait_accuracy_samples import _WaitSamples
from tests.hitl.host_load import HostLoad
from tests.hitl.sched_trace import SchedTrace
from tests.hitl.server2_case import Server2Case

SPACING = "hitl_arc_spacing_us"

_SOURCE = """
import time

func spacing_us() {{t i64 ns}} f64 {{
    prev $= t
    d := t - prev
    prev = t
    return f64(d) / 1000.0
}}

time.interval(period={period_us}us) -> time.now() -> spacing_us() -> {channel}
"""

_DURATION = 15 * sy.TimeSpan.SECOND
# The first fires after a start come while the runtime settles.
_WARMUP = sy.TimeSpan.SECOND
_STREAM_TIMEOUT = 30 * sy.TimeSpan.SECOND
# MSR 0x34 of an Intel CPU counts the system management interrupts since boot.
_COUNT_PAUSES = (
    "sudo -n modprobe msr && sudo -n dd if=/dev/cpu/0/msr bs=8 count=1 skip=52 "
    "iflag=skip_bytes status=none | od -An -tu8"
)
MAX_LISTED_FIRES = 20
"""The most late fires that a report lists one by one."""
_LOG_WARNINGS = ("Failed to set SCHED_FIFO", "failed to keep cores out of deep idle")


@dataclass(frozen=True)
class Bound:
    """How far the time between two fires of a timer may stray from its period. Each
    fire is late by at least 0, so the furthest stray is the worst lateness."""

    performance: Performance
    rate: sy.Rate
    max_us: float
    """The limit on the furthest stray."""
    p99_us: float | None = None
    """The limit on the 99th percentile of the strays, or None for no limit."""

    def strays(self, spacing_us: np.ndarray) -> np.ndarray:
        """Returns how far each spacing is from the period."""
        period_us = float(self.rate.period / sy.TimeSpan.MICROSECOND)
        strays: np.ndarray = np.abs(spacing_us - period_us)
        return strays

    def late(self, spacing_us: np.ndarray, seen: int, warmup: int, count: int) -> bool:
        """Returns whether a fire of spacing_us strays over the worst limit. The seen
        fires came before spacing_us. Only the fires from warmup to count matter."""
        judged = spacing_us[max(warmup - seen, 0) : max(count - seen, 0)]
        return bool((self.strays(judged) > self.max_us).any())

    def check(self, strays_us: np.ndarray) -> str | None:
        """Returns what is over a limit, or None if strays_us is within both."""
        over: list[str] = []
        p99, worst = np.percentile(strays_us, 99), strays_us.max()
        if self.p99_us is not None and p99 > self.p99_us:
            over.append(f"p99 {p99:.1f} µs, over the {self.p99_us:g} µs bound")
        if worst > self.max_us:
            over.append(f"worst {worst:.1f} µs, over the {self.max_us:g} µs bound")
        if not over:
            return None
        return f"{self.performance} at {int(self.rate)} Hz strayed {' and '.join(over)}"


def describe_late_fires(
    bound: Bound, judged_us: np.ndarray, stored_us: np.ndarray, times: np.ndarray
) -> str | None:
    """Describes the fires whose spacing strays over the worst limit of bound, or
    returns None if there are none. A late fire makes a long spacing, and often a short
    one next.

    :param judged_us: The spacings that the bound applies to.
    :param stored_us: The spacings that the Core stored, which hold judged_us.
    :param times: The time of each of stored_us, in nanoseconds.
    """
    late = judged_us[bound.strays(judged_us) > bound.max_us]
    if len(late) == 0:
        return None
    period_us = float(bound.rate.period / sy.TimeSpan.MICROSECOND)
    found = np.flatnonzero(np.isin(stored_us, late))
    listed = ", ".join(
        f"{str(np.datetime64(int(times[i]), 'ns'))[11:26]} "
        f"({stored_us[i] - period_us:+.1f} µs)"
        for i in found[:MAX_LISTED_FIRES]
    )
    if len(found) > MAX_LISTED_FIRES:
        listed += f", and {len(found) - MAX_LISTED_FIRES} more"
    return (
        f"{len(late)} spacings strayed over {bound.max_us:g} µs. The fires that end "
        f"them (UTC, stray): {listed or 'not in the stored data'}."
    )


def measure_past_pause(
    measure: Callable[[], str | None], pauses: Callable[[], int | None]
) -> str | None:
    """Returns the failure of measure, or None if it passes. Measures once more when the
    first try fails and the count of firmware pauses rose during it. A pause stops every
    CPU at once, so no thread can be on time. A count of None is unknown, and never
    counts as a rise."""
    before = pauses()
    failure = measure()
    if failure is None or before is None:
        return failure
    after = pauses()
    if after is None or after <= before:
        return failure
    return measure()


class _TimerSpacing(ArcCase):
    """Runs a timer at each level and rate of bounds, and fails if the time between
    fires strays from the period by more than the bound. The times come from the
    Driver's clock."""

    bounds: list[Bound]
    arc_source = ""
    arc_name_prefix = "HITLArcTimer"
    start_cmd_channel = "hitl_arc_timer_start_cmd"
    subscribe_channels: list[str] = []
    driver_is_local = False
    """Whether the Driver runs on the machine that runs the test."""

    def setup(self) -> None:
        create_channel(self.client, SPACING, data_type=sy.DataType.FLOAT64)
        super().setup()
        self.set_manual_timeout(len(self.bounds) * 60 + 120)

    def background_load(self) -> contextlib.AbstractContextManager[None]:
        """Returns the load that runs while the case measures."""
        return contextlib.nullcontext()

    def run(self) -> None:
        self._retrieve_rack()
        self.verify_sequence_execution()

    def verify_sequence_execution(self) -> None:
        self.log(f"{'level':<7} {'rate':>9} {'p99':>8} {'p99.9':>8} {'max':>8} (µs)")
        with self.background_load():
            results = [
                measure_past_pause(partial(self._measure, bound), self.pauses)
                for bound in self.bounds
            ]
        failures = [f for f in results if f is not None] + self.driver_warnings()
        if failures:
            self.fail("; ".join(failures))

    def driver_warnings(self) -> list[str]:
        """Returns the lines of the Driver log that say a level could not take hold."""
        return []

    def pauses(self) -> int | None:
        """Returns how many times the firmware has stopped the machine since boot, or
        None when the case cannot tell."""
        return None

    def on_late_fire(self) -> None:
        """Runs as soon as the test sees the first fire of a measurement that strays
        over the worst limit of its bound."""

    def on_measured(self, key: str) -> None:
        """Runs after each measurement. The key names its level and rate."""

    def _measure(self, bound: Bound) -> str | None:
        period_us = int(bound.rate.period / sy.TimeSpan.MICROSECOND)
        load = HostLoad() if self.driver_is_local else None
        since = sy.Timestamp.now()
        name = self.load_arc(
            _SOURCE.format(period_us=period_us, channel=SPACING),
            name_prefix=f"{self.arc_name_prefix}_{bound.performance}",
            performance=bound.performance,
        )
        warmup = int(bound.rate * _WARMUP.seconds)
        count = warmup + int(bound.rate * _DURATION.seconds)
        spacing = self._collect(bound, warmup, count)
        self.stop_arc_task(self._arc(name).task)
        busy = load.report() if load is not None else None
        judged = spacing[warmup:count]
        strays = bound.strays(judged)
        p99, p999 = np.percentile(strays, [99, 99.9])
        worst = strays.max()
        key = f"{bound.performance}_{int(bound.rate)}hz"
        self.on_measured(key)
        self.metrics[f"{key}_p99_us"] = float(p99)
        self.metrics[f"{key}_p999_us"] = float(p999)
        self.metrics[f"{key}_max_us"] = float(worst)
        failure = bound.check(strays)
        rate = f"{int(bound.rate)} Hz"
        self.log(
            f"{bound.performance:<7} {rate:>9} {p99:>8.1f} {p999:>8.1f} {worst:>8.1f}"
            + ("  over the bound" if failure else "")
        )
        if worst > bound.max_us:
            self._log_late_fires(bound, judged, since)
        if busy is not None:
            self.log(busy)
        return failure

    def _log_late_fires(
        self, bound: Bound, judged_us: np.ndarray, since: sy.Timestamp
    ) -> None:
        try:
            frame = self.client.read(sy.TimeRange(since, sy.Timestamp.MAX), [SPACING])
            report = describe_late_fires(
                bound,
                judged_us,
                frame[SPACING].to_numpy(),
                frame.time(SPACING).to_numpy().astype(np.int64),
            )
        except Exception as e:
            # Only the bounds decide the result, so this must not fail the test.
            self.log(f"Could not read the times of the late fires: {e}")
            return
        if report is not None:
            self.log(report)

    def _collect(self, bound: Bound, warmup: int, count: int) -> np.ndarray:
        values: list[np.ndarray] = []
        got = 0
        late = False
        timer = sy.Timer()
        with self.client.open_streamer(SPACING) as streamer:
            while got < count:
                if timer.elapsed() > _DURATION + _STREAM_TIMEOUT:
                    self.fail(f"Got {got} of {count} fires from the timer")
                frame = streamer.read(timeout=1)
                if frame is None or SPACING not in frame:
                    continue
                series = frame[SPACING].to_numpy()
                values.append(series)
                if not late and bound.late(series, got, warmup, count):
                    late = True
                    self.on_late_fire()
                got += len(series)
        return np.concatenate(values)


# Each worst bound is over the worst lateness in
# site/docs/src/docs/reference/control/arc/timing.mdx and the worst on the station, with
# headroom. Even with no Driver, server-2 stalls a core for about 0.1 ms now and then.
# One stall moves two spacings, so it passes p99 but not a tight bound on the worst.
_STALL_US = 300
# Deep sleep makes the idle cores of server-2 wake 0.38 ms late. High prevents it.
_RT_IDLE = [
    Bound("auto", 100 * sy.Rate.HZ, 500, p99_us=450),
    Bound("low", 100 * sy.Rate.HZ, 500, p99_us=450),
    Bound("medium", 100 * sy.Rate.HZ, 500, p99_us=450),
    Bound("high", 100 * sy.Rate.HZ, _STALL_US, p99_us=10),
]
_RT_LOADED = [
    Bound("auto", 100 * sy.Rate.HZ, _STALL_US, p99_us=25),
    Bound("low", 100 * sy.Rate.HZ, 250, p99_us=25),
    Bound("medium", 100 * sy.Rate.HZ, _STALL_US, p99_us=10),
    Bound("high", 100 * sy.Rate.HZ, _STALL_US, p99_us=10),
    Bound("auto", 1000 * sy.Rate.HZ, _STALL_US, p99_us=25),
    Bound("low", 1000 * sy.Rate.HZ, 250, p99_us=25),
    Bound("medium", 1000 * sy.Rate.HZ, 1500, p99_us=10),
    Bound("high", 1000 * sy.Rate.HZ, _STALL_US, p99_us=10),
    Bound("auto", 10_000 * sy.Rate.HZ, _STALL_US, p99_us=25),
    Bound("low", 10_000 * sy.Rate.HZ, _STALL_US, p99_us=25),
    Bound("medium", 10_000 * sy.Rate.HZ, _STALL_US, p99_us=10),
    Bound("high", 10_000 * sy.Rate.HZ, _STALL_US, p99_us=10),
]
_WINDOWS_IDLE = [
    Bound("auto", 100 * sy.Rate.HZ, 500),
    Bound("low", 100 * sy.Rate.HZ, 2500),
    Bound("medium", 100 * sy.Rate.HZ, 1000),
    Bound("high", 100 * sy.Rate.HZ, 500),
]
_WINDOWS_LOADED = [
    Bound("auto", 1000 * sy.Rate.HZ, 5000),
    Bound("low", 1000 * sy.Rate.HZ, 2000),
    Bound("medium", 1000 * sy.Rate.HZ, 5000),
    Bound("high", 1000 * sy.Rate.HZ, 5000),
]


class _OnServer2(Server2Case):
    def driver_warnings(self) -> list[str]:
        pattern = "|".join(_LOG_WARNINGS)
        lines = self.driver.ssh(f"grep -E '{pattern}' $HOME/hitl/driver.log; true")
        return [line for line in lines.splitlines() if line]

    def pauses(self) -> int | None:
        try:
            return int(self.driver.ssh(_COUNT_PAUSES))
        except (RuntimeError, ValueError, subprocess.TimeoutExpired) as e:
            self.log(f"Could not read the count of firmware pauses: {e}")
            return None


class Server2ArcTimer(_OnServer2, _TimerSpacing):
    """An Arc timer at 100 Hz on the idle real-time kernel of server-2."""

    bounds = _RT_IDLE


class Server2ArcTimerLoaded(_OnServer2, _TimerSpacing):
    """An Arc timer at 100 Hz, 1 kHz, and 10 kHz while stress-ng keeps every core of
    server-2 busy. A fire over the worst limit saves a scheduler trace, which shows what
    ran in place of the timer or what it waited for."""

    bounds = _RT_LOADED
    trace: SchedTrace | None = None
    """The running trace, or None when it did not start."""

    def on_late_fire(self) -> None:
        if self.trace is None:
            return
        with self._try_to("freeze the scheduler trace"):
            self.trace.freeze()

    def on_measured(self, key: str) -> None:
        if self.trace is None or not self.trace.frozen:
            return
        with self._try_to("save the scheduler trace"):
            path = self.trace.save(self.results_dir, key)
            self.log(f"Saved the scheduler trace of the late fire to {path.name}")

    @contextlib.contextmanager
    def background_load(self) -> Iterator[None]:
        seconds = len(self.bounds) * 60
        # stress-ng stops on its own, so a run that dies leaves no load behind.
        self.driver.ssh(
            "setsid nohup stress-ng --cpu 0 --vm 2 --vm-bytes 1G --hdd 1 "
            f"--timeout {seconds}s > /dev/null 2>&1 < /dev/null & sleep 1; "
            "pgrep -x stress-ng > /dev/null || "
            "{ echo 'stress-ng did not start'; exit 1; }"
        )
        trace = SchedTrace(self.driver.ssh, self.driver.fetch)
        try:
            # A trace that does not start fails the test, but the bounds still count.
            with self._try_to("start the scheduler trace"):
                trace.start()
                self.trace = trace
            yield
        finally:
            self.driver.ssh("pkill -x stress-ng; true")
            with self._try_to("remove the scheduler trace"):
                trace.stop()


class Server2WaitSamples(Server2Case, _WaitSamples):
    """The waits of a sequence at High on the real-time kernel of server-2. High keeps
    the cores out of deep sleep, which holds a wake up to 0.4 ms."""

    profile_ms = [20, 10, 5, 1]
    driver_os = "Linux RT"
    performance: Performance | None = "high"


class _OnEmbeddedDriver(ArcCase):
    driver_is_local = True

    def _retrieve_rack(self) -> None:
        self.rack = self.client.racks.retrieve_embedded_rack()
        self.log(f"Selecting rack: {self.rack.name} (key: {self.rack.key})")


class WindowsArcTimer(_OnEmbeddedDriver, _TimerSpacing):
    """An Arc timer at 100 Hz on the embedded Driver of the idle Windows machine."""

    bounds = _WINDOWS_IDLE


class WindowsArcTimerLoaded(_OnEmbeddedDriver, _TimerSpacing):
    """An Arc timer at 1 kHz on the embedded Driver while a busy process runs on each
    core of the Windows machine. The conductor starts the processes, so it must run on
    that machine."""

    bounds = _WINDOWS_LOADED

    @contextlib.contextmanager
    def background_load(self) -> Iterator[None]:
        seconds = len(self.bounds) * 60
        # Each process stops on its own, so a run that dies leaves no load behind.
        spin = (
            f"import time\nend = time.time() + {seconds}\nwhile time.time() < end: pass"
        )
        procs = [
            subprocess.Popen([sys.executable, "-c", spin])
            for _ in range(os.cpu_count() or 1)
        ]
        try:
            yield
        finally:
            for proc in procs:
                proc.kill()
                proc.wait()


class WindowsWaitSamples(_OnEmbeddedDriver, _WaitSamples):
    """The waits of a sequence on the embedded Driver of the Windows machine."""

    profile_ms = [20, 10, 5]
