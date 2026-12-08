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
from collections.abc import Iterator
from dataclasses import dataclass

import numpy as np

import synnax as sy
from framework.utils import create_indexed_pair
from synnax.arc.task import Performance
from tests.arc.arc import ArcCase
from tests.arc.wait_accuracy_samples import _WaitSamples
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
_LOG_WARNINGS = ("Failed to set SCHED_FIFO", "failed to keep cores out of deep idle")


@dataclass(frozen=True)
class Bound:
    """The furthest that the time between two fires of a timer may stray from its
    period. Each fire is late by at least 0, so the bound is the worst lateness."""

    performance: Performance
    rate: sy.Rate
    max_us: float


class _TimerSpacing(ArcCase):
    """Runs a timer at each level and rate of bounds, and fails if the time between two
    fires strays from the period by more than the bound. The times come from the
    Driver's clock."""

    bounds: list[Bound]
    arc_source = ""
    arc_name_prefix = "HITLArcTimer"
    start_cmd_channel = "hitl_arc_timer_start_cmd"
    subscribe_channels: list[str] = []

    def setup(self) -> None:
        create_indexed_pair(self.client, SPACING, data_type=sy.DataType.FLOAT64)
        super().setup()
        self.set_manual_timeout(len(self.bounds) * 60 + 120)

    def background_load(self) -> contextlib.AbstractContextManager[None]:
        """Returns the load that runs while the case measures."""
        return contextlib.nullcontext()

    def run(self) -> None:
        self._retrieve_rack()
        self.verify_sequence_execution()

    def verify_sequence_execution(self) -> None:
        self.log(f"{'level':<7} {'rate':>9} {'p99':>8} {'max':>8} {'bound':>8} (µs)")
        with self.background_load():
            results = [self._measure(bound) for bound in self.bounds]
        failures = [f for f in results if f is not None] + self.driver_warnings()
        if failures:
            self.fail("; ".join(failures))

    def driver_warnings(self) -> list[str]:
        """Returns the lines of the Driver log that say a level could not take hold."""
        return []

    def _measure(self, bound: Bound) -> str | None:
        period_us = float(bound.rate.period / sy.TimeSpan.MICROSECOND)
        name = self.load_arc(
            _SOURCE.format(period_us=int(period_us), channel=SPACING),
            name_prefix=f"{self.arc_name_prefix}_{bound.performance}",
            performance=bound.performance,
        )
        warmup = int(bound.rate * _WARMUP.seconds)
        count = warmup + int(bound.rate * _DURATION.seconds)
        spacing = self._collect(count)
        self.stop_arc_task(self._arc(name).task)
        deviation = np.abs(spacing[warmup:count] - period_us)
        p99, worst = np.percentile(deviation, 99), deviation.max()
        key = f"{bound.performance}_{int(bound.rate)}hz"
        self.metrics[f"{key}_p99_us"] = float(p99)
        self.metrics[f"{key}_max_us"] = float(worst)
        rate = f"{int(bound.rate)} Hz"
        over = worst > bound.max_us
        self.log(
            f"{bound.performance:<7} {rate:>9} {p99:>8.1f} {worst:>8.1f} "
            f"{bound.max_us:>8.0f}" + ("  over the bound" if over else "")
        )
        if over:
            return (
                f"{bound.performance} at {rate} strayed {worst:.0f} µs, over the "
                f"{bound.max_us:g} µs bound"
            )
        return None

    def _collect(self, count: int) -> np.ndarray:
        values: list[np.ndarray] = []
        got = 0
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
                got += len(series)
        return np.concatenate(values)


# Each bound is over the worst lateness in
# site/docs/src/docs/reference/control/arc/timing.mdx and the worst on the station, with
# headroom. Deep sleep makes the idle cores of server-2 wake 0.38 ms late.
_RT_IDLE = [
    Bound("auto", 100 * sy.Rate.HZ, 500),
    Bound("low", 100 * sy.Rate.HZ, 500),
    Bound("medium", 100 * sy.Rate.HZ, 500),
    Bound("high", 100 * sy.Rate.HZ, 50),
]
_RT_LOADED = [
    Bound("auto", 100 * sy.Rate.HZ, 100),
    Bound("low", 100 * sy.Rate.HZ, 250),
    Bound("medium", 100 * sy.Rate.HZ, 50),
    Bound("high", 100 * sy.Rate.HZ, 50),
    Bound("auto", 1000 * sy.Rate.HZ, 100),
    Bound("low", 1000 * sy.Rate.HZ, 250),
    Bound("medium", 1000 * sy.Rate.HZ, 1500),
    Bound("high", 1000 * sy.Rate.HZ, 100),
    Bound("auto", 10_000 * sy.Rate.HZ, 300),
    Bound("low", 10_000 * sy.Rate.HZ, 300),
    Bound("medium", 10_000 * sy.Rate.HZ, 300),
    Bound("high", 10_000 * sy.Rate.HZ, 300),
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


class Server2ArcTimer(_OnServer2, _TimerSpacing):
    """An Arc timer at 100 Hz on the idle real-time kernel of server-2."""

    bounds = _RT_IDLE


class Server2ArcTimerLoaded(_OnServer2, _TimerSpacing):
    """An Arc timer at 100 Hz, 1 kHz, and 10 kHz while stress-ng keeps every core of
    server-2 busy."""

    bounds = _RT_LOADED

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
        try:
            yield
        finally:
            self.driver.ssh("pkill -x stress-ng; true")


class Server2WaitSamples(Server2Case, _WaitSamples):
    """The waits of a sequence at High on the real-time kernel of server-2. High keeps
    the cores out of deep sleep, which holds a wake up to 0.4 ms."""

    profile_ms = [20, 10, 5, 1]
    driver_os = "Linux RT"
    performance: Performance | None = "high"


class _OnEmbeddedDriver(ArcCase):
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
