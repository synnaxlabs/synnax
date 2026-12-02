#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""A Driver that a test installs as the service of another machine of the HITL station,
the way the install docs say."""

import shlex
from abc import abstractmethod
from uuid import UUID

import synnax as sy
from framework.utils import create_indexed_pair
from synnax.arc.task import Task as ArcTask
from tests.driver.task import StatusWatch, expect_status
from tests.hitl.remote_driver_case import DRIVER, RemoteDriverCase

_ENV_FILE = "/etc/synnax/driver.env"
_STATE_DIR = "/var/lib/synnax-driver/state"
_TICK = "hitl_service_tick"
_SOURCE = f"""
import time

time.interval(period=100ms) -> time.now() -> {_TICK}
"""
_TICKS = 5
_TICK_TIMEOUT = 30 * sy.TimeSpan.SECOND
# The service waits 5 s before it starts a Driver that failed.
_RESTART_TIMEOUT = 30 * sy.TimeSpan.SECOND


class ServiceCase(RemoteDriverCase):
    """Installs the Driver as the service of the machine, which logs in with the
    username and password of its environment file, then kills the Driver. Checks that
    the service starts it again with the same rack, and that an auto-start Arc task runs
    again. Teardown uninstalls the service and deletes the environment file, which
    holds the password of the Core."""

    _log_mark: str
    _arc_key: UUID | None = None

    @abstractmethod
    def mark_log(self) -> str:
        """Returns where the log of the service ends now."""

    @abstractmethod
    def log_command(self, mark: str) -> str:
        """Returns a shell command that prints the log of the service after mark."""

    def prepare_binary(self) -> None:
        conn = self.synnax_connection
        env = " ".join(
            shlex.quote(line)
            for line in (
                f"SYNNAX_DRIVER_HOST={conn.server_address}",
                f"SYNNAX_DRIVER_PORT={conn.port}",
                f"SYNNAX_DRIVER_USERNAME={conn.username}",
                f"SYNNAX_DRIVER_PASSWORD={conn.password}",
            )
        )
        self._log_mark = self.mark_log()
        # A state file of an earlier run would log in as a rack that its teardown
        # deleted.
        self.ssh(
            f"sudo -n rm -rf {_STATE_DIR} && sudo -n $HOME/hitl/synnax-driver install "
            f"&& printf '%s\\n' {env} | sudo -n tee {_ENV_FILE} > /dev/null"
        )

    def start_driver(self) -> None:
        self._driver_started = True
        self.ssh(f"sudo -n {DRIVER} start")

    def stop_driver(self) -> None:
        # Teardown copies driver.log into the results.
        self.ssh(
            f"sudo -n {DRIVER} stop; "
            f"{self.log_command(self._log_mark)} > $HOME/hitl/driver.log"
        )

    def run(self) -> None:
        create_indexed_pair(self.client, _TICK, data_type=sy.DataType.INT64)
        arc = self.client.arcs.create(
            name="HITL Service Crash", text=sy.Text(raw=_SOURCE), mode="text"
        )
        self._arc_key = arc.key
        internal = self.client.arcs.update_task(arc.key, rack=self.rack.key)
        assert internal is not None
        tsk = ArcTask(internal=internal)
        tsk.config.auto_start = True
        self.client.tasks.configure(tsk)
        # A Driver starts an auto-start task only when the Driver starts.
        tsk.start()
        self._wait_for_ticks()
        killed = self._driver_pid()
        self.log("Testing: the service starts the Driver again after a kill")
        with StatusWatch(self.client, [tsk.key]) as watch:
            self.ssh(f"sudo -n kill -9 {killed}")
            started = watch.wait(
                lambda s: s.message == "Started task",
                timeout=_RESTART_TIMEOUT,
                expected='"Started task"',
            )
        expect_status(
            started,
            variant="success",
            message="Started task",
            description="",
            running=True,
        )
        if (pid := self._driver_pid()) == killed:
            raise AssertionError(f"Driver {killed} still runs after the kill")
        restarted = self.wait_for_rack("success")
        if restarted.key != self.rack.key:
            raise AssertionError(
                f"Driver enrolled rack {restarted.key} instead of {self.rack.key}"
            )
        self.log(f"Driver {pid} replaced Driver {killed}")
        self._wait_for_ticks()

    def teardown(self) -> None:
        try:
            if self._arc_key is not None:
                with self._try_to("delete the Arc"):
                    self.client.arcs.delete(self._arc_key)
            super().teardown()
        finally:
            with self._try_to("uninstall the Driver service"):
                self.ssh(
                    f"sudo -n {DRIVER} uninstall; "
                    f"sudo -n rm -rf {_ENV_FILE} {_STATE_DIR}"
                )

    def _wait_for_ticks(self) -> None:
        got = 0
        timer = sy.Timer()
        with self.client.open_streamer(_TICK) as streamer:
            while got < _TICKS and timer.elapsed() < _TICK_TIMEOUT:
                frame = streamer.read(timeout=1)
                if frame is not None and _TICK in frame:
                    got += len(frame[_TICK])
        if got < _TICKS:
            raise AssertionError(f"Got {got} of {_TICKS} ticks in {_TICK_TIMEOUT}")

    def _driver_pid(self) -> int:
        pids = self.ssh("pgrep -x synnax-driver; true").split()
        if len(pids) != 1:
            raise AssertionError(f"Expected one Driver process, found {pids}")
        return int(pids[0])
