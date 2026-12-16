#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
import subprocess
from pathlib import Path

import synnax as sy
from framework import wait
from framework.proxy import SeverableProxy
from framework.utils import hold
from tests.driver.outage_case import Fault, eventually, gap_bound
from tests.driver.outage_counter import (
    SPACING,
    STATUS_TIMEOUT,
    CounterCase,
    check_run,
    running,
)

COUNTER = "outage_new_minor"
NEEDS_UPDATE = "Driver needs an update"
# The time that the outage lasts past the gap bound.
PAST_BOUND = 5 * sy.TimeSpan.SECOND
# The time that the old Driver runs beside the new Core after it asks for an update.
BESIDE = 15 * sy.TimeSpan.SECOND
# The samples after the update that show that the task runs again.
AFTER_SAMPLES = 500
DRAIN_TIMEOUT = 2 * sy.TimeSpan.MINUTE


def _version(binary: Path) -> str:
    """Returns the version stamp of a Core or Driver binary."""
    out = subprocess.run(
        [str(binary), "version"],
        check=True,
        timeout=60,
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
    ).stdout
    found = re.search(r"Synnax (?:Driver v)?(\d+\.\d+\.\d+)", out)
    assert found is not None, out
    return found.group(1)


def _minor(version: str) -> tuple[int, int]:
    major, minor, _ = version.split(".")
    return int(major), int(minor)


def _needs_update(status: sy.rack.Status) -> bool:
    return status.message == NEEDS_UPDATE


def _updated(status: sy.rack.Status) -> bool:
    return (
        status.details is not None
        and status.details.running
        and not _needs_update(status)
    )


class _OutageNewMinor(CounterCase):
    """The Core comes back from an outage one minor newer than the Driver. The Arc
    counts on and the Driver asks for an update, but sends no count to the Core. An
    updated Driver on the same state sends them all.

    The suite has one Core build, one minor above the release Driver. Until the
    outage, the proxy gives the Driver the Driver's own version as that of the Core."""

    def first_driver(self) -> Path | None:
        return self.options.release_driver_binary

    def prepare_link(self, proxy: SeverableProxy) -> None:
        core, driver = self.options.core_binary, self.options.release_driver_binary
        assert core is not None and driver is not None
        self._core_version, self._driver_version = _version(core), _version(driver)
        major, minor = _minor(self._driver_version)
        if _minor(self._core_version) != (major, minor + 1):
            self.fail(
                f"Core {self._core_version} is not one minor above Driver "
                f"{self._driver_version}"
            )
        proxy.replace(self._core_version.encode(), self._driver_version.encode())

    def setup(self) -> None:
        self.set_manual_timeout(300)
        if self.options.driver_binary is None:
            self.skip("needs --driver-binary")
        super().setup()

    def _upgrade(self) -> None:
        assert self._core is not None and self._proxy is not None
        self._proxy.keep()
        # A stall leaves the Core up, so the upgrade restarts it. After a kill, the end
        # of the outage starts it.
        if self.fault is Fault.STALL:
            self._core.restart()

    def run(self) -> None:
        start = sy.Timestamp.now()
        task = self.start_counter(COUNTER, auto_start=True)

        outage = self.outage(gap_bound(self.fault) + PAST_BOUND, during=self._upgrade)
        rack = wait.rack(
            self.core,
            _needs_update,
            key=self.rack.key,
            since=outage.end,
            timeout=STATUS_TIMEOUT,
        )
        assert rack.status is not None
        for version in (self._core_version, self._driver_version):
            if version not in rack.status.description:
                self.fail(f"The rack status does not name {version}: {rack.status}")
        hold(BESIDE, reason="the Driver runs beside the Core that it cannot work with")
        # The spool holds the counts of the outage, so a drain of it shows from the cut.
        times, _ = self.read_counts(
            COUNTER, sy.TimeRange(outage.cut, sy.Timestamp.now())
        )
        if len(times) > 0:
            self.fail(f"The old Driver sent {len(times)} counts to the new Core")

        assert self._driver is not None
        stopping = sy.Timestamp.now()
        if not self._driver.restart(self.options.driver_binary):
            self.fail("The old Driver did not stop in time")
        restarted = sy.Timestamp.now()
        wait.rack(
            self.core,
            _updated,
            key=self.rack.key,
            since=restarted,
            timeout=STATUS_TIMEOUT,
        )
        again = wait.task(
            self.core, task.key, running, since=restarted, timeout=STATUS_TIMEOUT
        )
        wait.samples(
            self.core, COUNTER, AFTER_SAMPLES, since=restarted, timeout=STATUS_TIMEOUT
        )
        end = sy.Timestamp.now()

        def check() -> None:
            times, counts = self.read_counts(COUNTER, sy.TimeRange(start, restarted))
            check_run(COUNTER, times, counts, outage=outage)
            last = sy.Timestamp(int(times[-1]))
            if last < stopping - SPACING:
                raise AssertionError(
                    f"{COUNTER} ends at {last}, before the stop of the old Driver at "
                    f"{stopping}"
                )

        eventually(check, DRAIN_TIMEOUT)
        times, counts = self.read_counts(COUNTER, sy.TimeRange(restarted, end))
        if counts[0] != 1:
            self.fail(f"{COUNTER} starts again at {counts[0]}, not 1")
        first = sy.Timestamp(int(times[0]))
        if first > again.time + SPACING:
            self.fail(
                f"{COUNTER} starts again at {first}, after the task ran at {again.time}"
            )
        check_run(COUNTER, times, counts, outage=outage)


class OutageNewMinorKill(_OutageNewMinor):
    fault = Fault.KILL


class OutageNewMinorStall(_OutageNewMinor):
    fault = Fault.STALL
