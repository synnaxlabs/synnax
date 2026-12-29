#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""A Core and a standalone Driver of a test's own, and the faults that cut them apart.

The Driver dials the Core through a SeverableProxy, so a test can stall the link as a
silent network loss does. The test client dials the Core itself, so it reads the Core
through a stall.
"""

import dataclasses
import re
from collections.abc import Callable, Mapping
from dataclasses import dataclass
from enum import Enum
from pathlib import Path

import numpy as np
from examples.modbus import ModbusSim

import synnax as sy
from framework import cores, drivers, resources, wait
from framework.proxy import SeverableProxy
from framework.test_case import TestCase
from framework.utils import hold

_START_TIMEOUT = 60 * sy.TimeSpan.SECOND
# The Driver pings a silent Core after the keepalive time and drops the connection when
# the ping goes unanswered for the timeout. These are the Driver defaults.
KEEPALIVE_TIME = 10 * sy.TimeSpan.SECOND
KEEPALIVE_TIMEOUT = 20 * sy.TimeSpan.SECOND
_LOST_SPOOLED = re.compile(
    rb"^.*(?:Dropped spooled frames|Set aside \d+ spool segments)\. .*$", re.MULTILINE
)
# Covers the time to fail the writes of a dropped connection.
GAP_MARGIN = 5 * sy.TimeSpan.SECOND


class Fault(Enum):
    RESTART = "restart"
    KILL = "kill"
    STALL = "stall"
    """The link goes silent: a proxy stall, or a firewall that drops packets."""
    RESET = "reset"
    """The link resets each connection and refuses new ones. The Core keeps running."""


# The Core saves the index of a Driver writer this often, so a killed Core loses up to
# this much data that it took before the outage. The Driver gets no ack for a write, so
# it cannot count that loss. SY-7436 makes each commit durable; remove this allowance
# when it merges.
INDEX_PERSIST_INTERVAL = 1 * sy.TimeSpan.SECOND
# The time before the outage that a gap may start, less the spacing of the samples.
LEAD = {
    Fault.RESTART: sy.TimeSpan(0),
    Fault.KILL: INDEX_PERSIST_INTERVAL,
    Fault.STALL: sy.TimeSpan(0),
    Fault.RESET: sy.TimeSpan(0),
}


def gap_bound(fault: Fault) -> sy.TimeSpan:
    """Returns the longest gap that the start of an outage by fault may leave in the
    data."""
    # A restart, kill, or reset closes the connection, so the Driver finds it at once.
    if fault is not Fault.STALL:
        return GAP_MARGIN
    return KEEPALIVE_TIME + KEEPALIVE_TIMEOUT + GAP_MARGIN


@dataclass(frozen=True)
class Outage:
    """One outage. start comes just before the fault and cut just after it, so no sample
    that the Driver takes after cut reaches the Core before end."""

    fault: Fault
    start: sy.Timestamp
    cut: sy.Timestamp
    end: sy.Timestamp


def at_start(at: sy.Timestamp, outage: Outage, spacing: sy.TimeSpan) -> bool:
    """Returns true if a gap of samples at spacing may start at at: from the data that a
    killed Core loses before the outage, until the Driver finds the fault."""
    lead = LEAD[outage.fault] + spacing
    return outage.start - lead <= at <= outage.start + gap_bound(outage.fault)


def start_loss(
    times: np.ndarray, *, outage: Outage, period: sy.TimeSpan, spacing: sy.TimeSpan
) -> int:
    """Returns the samples at period that are missing at the start of outage. A sample
    takes up to spacing to reach the Core.

    :raises AssertionError: If the loss lasts longer than the gap bound of the outage.
    """
    diffs = np.diff(times.astype(np.int64))
    near = [
        int(d)
        for t, d in zip(times[:-1], diffs, strict=True)
        if at_start(sy.Timestamp(int(t)), outage, spacing)
    ]
    samples = round(max(near, default=0) / int(period)) - 1
    return loss(samples, outage=outage, period=period)


def loss(samples: int, *, outage: Outage, period: sy.TimeSpan) -> int:
    """Returns samples, the samples at period that are missing at the start of outage.

    :raises AssertionError: If they span more than the gap bound of the outage.
    """
    samples = max(0, samples)
    bound = gap_bound(outage.fault)
    if samples * period > bound:
        raise AssertionError(f"{samples} samples at {period} are missing, over {bound}")
    return samples


def check_gap(
    channel: str,
    times: np.ndarray,
    *,
    outage: Outage,
    spacing: sy.TimeSpan,
) -> sy.TimeSpan:
    """Checks that samples at times have no repeat and no gap longer than spacing,
    except one gap that starts near the start of the outage and lasts at most its
    bound.

    :returns: The length of that gap, or zero when there is none.
    :raises AssertionError: If the samples break the rule.
    """
    diffs = np.diff(times.astype(np.int64))
    if (diffs <= 0).any():
        i = int(np.argmax(diffs <= 0))
        raise AssertionError(f"{channel} repeats or goes back at {times[i + 1]}")
    gaps = np.flatnonzero(diffs > int(spacing))
    if len(gaps) == 0:
        return sy.TimeSpan(0)
    if len(gaps) > 1:
        spans = [
            f"{sy.Timestamp(int(times[i]))} for {sy.TimeSpan(int(diffs[i]))}"
            for i in gaps
        ]
        raise AssertionError(f"{channel} has {len(gaps)} gaps: {spans}")
    i = int(gaps[0])
    at = sy.Timestamp(int(times[i]))
    length = sy.TimeSpan(int(diffs[i]))
    bound = gap_bound(outage.fault)
    if not at_start(at, outage, spacing):
        raise AssertionError(
            f"{channel} has a gap at {at}, not at the outage start {outage.start}"
        )
    if length > bound:
        raise AssertionError(f"{channel} has a gap of {length} at {at}, over {bound}")
    return length


def eventually(
    check: Callable[[], None],
    timeout: sy.TimeSpan,
    interval: sy.CrudeTimeSpan = 1 * sy.TimeSpan.SECOND,
) -> None:
    """Runs check until it passes, as the Driver delivers the outage data to the Core.

    :raises AssertionError: The last failure of check, if it does not pass within
        timeout.
    """
    last: AssertionError | None = None

    def passed() -> bool | None:
        nonlocal last
        try:
            check()
        except AssertionError as e:
            last = e
            return None
        return True

    if sy.poll(passed, timeout=timeout, interval=interval) is None:
        assert last is not None
        raise last


def dropped(status: sy.task.Status | None) -> int:
    """Returns the frames that a task status reports as dropped."""
    if status is None or status.message != "Dropped frames":
        return 0
    return sum(int(n) for n in re.findall(r"Dropped (\d+) frame", status.description))


def lost_spooled(log: bytes) -> list[str]:
    """Returns the lines of a Driver log that report spooled frames as lost."""
    return [line.decode(errors="replace") for line in _LOST_SPOOLED.findall(log)]


def hold_outage(
    fault: Fault,
    length: sy.TimeSpan,
    *,
    cut: Callable[[], None],
    join: Callable[[], None],
    during: Callable[[], None] | None = None,
) -> Outage:
    """Cuts a Driver from its Core by fault with cut, holds the outage for length, then
    joins them with join.

    :param during: Runs once the Driver may have found the fault, at the gap bound
        after the start. The outage lasts at least as long as it runs.
    :returns: The times the outage started and ended.
    """
    start = sy.Timestamp.now()
    cut()
    cut_at = sy.Timestamp.now()
    if during is not None:
        hold(gap_bound(fault), reason="until the Driver finds the fault")
        during()
    hold(
        max(sy.TimeSpan(0), length - (sy.Timestamp.now() - start)),
        reason="the length of the outage",
    )
    join()
    return Outage(fault=fault, start=start, cut=cut_at, end=sy.Timestamp.now())


def rack_running(status: sy.rack.Status) -> bool:
    """Returns true if a rack status reports a running Driver."""
    return status.details is not None and status.details.running


class OutageCase(TestCase):
    """Runs a Core and a standalone Driver of the test's own. Subclasses set fault and
    call outage."""

    fault: Fault
    driver_outage: Mapping[str, str | int | float] | None = None
    """More settings of the outage section of the Driver config."""

    _core: cores.Process | None = None
    _driver: drivers.Process | None = None
    _proxy: SeverableProxy | None = None

    def first_driver(self) -> Path | None:
        """Returns the Driver binary that setup starts."""
        return self.options.driver_binary

    def samples_dir(self) -> Path | None:
        """Returns the folder that takes the samples of the Core, or None for its data
        directory. Setup calls it once, before it starts the Core."""
        return None

    def prepare_link(self, proxy: SeverableProxy) -> None:
        """Runs before the Driver first dials the Core through proxy."""

    def setup(self) -> None:
        self.set_manual_timeout(300)
        core_binary = self.options.core_binary
        driver_binary = self.first_driver()
        if core_binary is None or driver_binary is None:
            self.skip("needs --core-binary and --driver-binary")
        self._core = cores.start_isolated(
            binary=core_binary,
            login=self.synnax_connection,
            log_path=self.results_dir / "core.log",
            samples=self.samples_dir(),
        )
        connection = self._core.core.connection
        self._proxy = SeverableProxy(target_port=connection.port)
        self.prepare_link(self._proxy)
        self._driver = drivers.Process(
            binary=driver_binary,
            connection=dataclasses.replace(
                connection, server_address="127.0.0.1", port=self._proxy.port
            ),
            log_path=self.results_dir / "driver.log",
            outage=self.driver_outage,
        )
        self._connection = connection
        self.core = connection.create_client()
        self.rack = wait.rack(
            self.core,
            rack_running,
            since=sy.Timestamp(0),
            timeout=_START_TIMEOUT,
        )

    def outage(
        self, length: sy.TimeSpan, during: Callable[[], None] | None = None
    ) -> Outage:
        """Cuts the Driver from the Core by the fault of the case for length, then
        joins them and waits until the Driver reports itself running again.

        :param during: Runs once the Driver may have found the fault, at the gap bound
            after the start. The outage lasts at least as long as it runs.
        :returns: The times the outage started and ended.
        """
        assert self._core is not None and self._proxy is not None
        core, proxy = self._core, self._proxy
        self.log(f"Starting a {self.fault.value} outage of {length}")
        cut: Callable[[], None]
        join: Callable[[], None]
        if self.fault is Fault.RESTART:
            cut, join = core.stop, core.start
        elif self.fault is Fault.KILL:
            cut, join = core.kill, core.start
        elif self.fault is Fault.STALL:
            cut, join = proxy.stall, proxy.resume
        else:
            raise ValueError(f"OutageCase cannot make a {self.fault.value} outage")
        outage = hold_outage(self.fault, length, cut=cut, join=join, during=during)
        # A client does not outlive the Core it connected to.
        self.core = self._connection.create_client()
        wait.rack(
            self.core,
            rack_running,
            key=self.rack.key,
            since=outage.end,
            timeout=_START_TIMEOUT,
        )
        self.log("The Driver reconnected")
        return outage

    def check_spool_delivered(self) -> None:
        """Stops the Driver, then checks that it exited cleanly and reported no spooled
        frame as lost since its last restart. The Driver reports the result of a drain
        before a clean exit, but after the spool is empty. Call it once the Core has the
        samples of the spool."""
        assert self._driver is not None
        code = self._driver.stop()
        if code is None:
            self.fail("The Driver did not stop in time")
        if code != 0:
            self.fail(f"The Driver exited with code {code}")
        lines = lost_spooled(self._driver.log())
        if lines:
            self.fail(f"The Driver reported spooled frames as lost: {lines[-1]}")

    def teardown(self) -> None:
        try:
            if self._driver is not None:
                with self._try_to("stop the Driver"):
                    self._driver.stop()
            if self._proxy is not None:
                with self._try_to("close the proxy"):
                    self._proxy.close()
            if self._core is not None:
                with self._try_to("stop the Core"):
                    cores.stop([self._core])
        finally:
            super().teardown()


class ModbusOutageCase(OutageCase):
    """An OutageCase that also runs the Modbus simulator, started after the Core."""

    _sim: ModbusSim | None = None

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.simulator(ModbusSim.device_name)}

    def setup(self) -> None:
        super().setup()
        self._sim = ModbusSim()
        self._sim.start()

    def teardown(self) -> None:
        try:
            if self._sim is not None:
                with self._try_to("stop the Modbus simulator"):
                    self._sim.stop()
        finally:
            super().teardown()
