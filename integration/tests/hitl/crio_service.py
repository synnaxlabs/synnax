#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The NI Linux Real-Time Driver on the cRIO, installed as its init.d service."""

import synnax as sy
from framework.utils import hold
from tests.hitl.crio_case import CRIO
from tests.hitl.remote_driver import DRIVER
from tests.hitl.service_case import ServiceCase, ServiceDriver

_LOG = "/var/log/synnax-driver.log"
# The supervisor waits 5 s before it starts a Driver that failed.
_START_TIMEOUT = 15 * sy.TimeSpan.SECOND
# The Driver takes up to 5 s to stop.
_STOP_WINDOW = 10 * sy.TimeSpan.SECOND


class _CRIOService(ServiceDriver, CRIO):
    def mark_log(self) -> str:
        return self.ssh(f"stat -c %s {_LOG} 2>/dev/null || echo 0").strip()

    def log_command(self, mark: str) -> str:
        return f"tail -c +{int(mark) + 1} {_LOG}"


class CRIOServiceCrash(ServiceCase[_CRIOService]):
    """Kills the Driver of the init.d service on the cRIO. Also checks the supervisor of
    the init.d script, which systemd replaces on Linux: a start of the running service
    keeps its Driver, the supervisor does not start a Driver a 4th time in 60 s, and an
    uninstall stops the service."""

    machine = _CRIOService

    def run(self) -> None:
        super().run()
        self.log("Testing: a start of the running service keeps its Driver")
        pid = self.driver.pid()
        self.driver.ssh(f"sudo -n {DRIVER} start")
        hold(_STOP_WINDOW, reason="a Driver that the start stopped exits in this time")
        if (after := self.driver.pid()) != pid:
            raise AssertionError(f"Driver {after} replaced Driver {pid} on a start")
        self.log("Testing: the supervisor gives up after 3 starts in 60 s")
        # A new supervisor has no earlier starts.
        self.driver.ssh(f"sudo -n {DRIVER} restart")
        for start in (2, 3):
            killed = self.driver.pid()
            self.driver.ssh(f"sudo -n kill -9 {killed}")
            if self._wait_for_new_driver(killed) is None:
                raise AssertionError(f"The supervisor did not do start {start}")
        killed = self.driver.pid()
        self.driver.ssh(f"sudo -n kill -9 {killed}")
        if (extra := self._wait_for_new_driver(killed)) is not None:
            raise AssertionError(f"The supervisor did start 4, Driver {extra}")
        self.log("Testing: an uninstall stops the running service")
        self.driver.ssh(f"sudo -n {DRIVER} start")
        self.driver.pid()
        self.driver.ssh(f"sudo -n {DRIVER} uninstall")
        hold(_STOP_WINDOW, reason="a supervisor left by the uninstall starts a Driver")
        # The brackets keep pgrep from matching the command line of this shell.
        if left := self.driver.ssh(
            "pgrep -x synnax-driver; pgrep -f 'init.d/[s]ynnax-driver supervise'; true"
        ).split():
            raise AssertionError(f"Processes {left} still run after the uninstall")

    def _wait_for_new_driver(self, killed: int) -> int | None:
        """Returns the Driver that replaces killed, or None after _START_TIMEOUT."""

        def started() -> int | None:
            pids = [
                int(p) for p in self.driver.ssh("pgrep -x synnax-driver; true").split()
            ]
            return next((p for p in pids if p != killed), None)

        return sy.poll(started, timeout=_START_TIMEOUT, interval=0.5)
