#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from examples.modbus import ModbusSim

import synnax as sy
from framework import wait
from framework.proxy import SeverableProxy
from framework.utils import create_time_index
from tests.driver.outage_case import Fault, ModbusOutageCase, eventually
from tests.driver.task import is_running
from x import net

# The server that drops and returns in the outage, and its read task.
RETURNED = "outage_statuses_returned"
# The server that drops in the outage and stays down, and its read task.
LOST = "outage_statuses_lost"

SCANNER_TYPE = "modbus_scan"
# A server gets its status from a scan. The default scan period is as long as
# CURRENT_TIMEOUT.
SCAN_RATE = 1 * sy.Rate.HZ
SAMPLE_RATE = 100 * sy.Rate.HZ
STREAM_RATE = 25 * sy.Rate.HZ
WARM_UP_SAMPLES = 100
STATUS_TIMEOUT = 30 * sy.TimeSpan.SECOND
# The longest time for the Driver to see that a server dropped or returned.
CHANGE_TIMEOUT = 15 * sy.TimeSpan.SECOND
# The replies of a server that show that its read task runs again.
RECOVERED_REPLIES = 10
# The longest time from the return of the Core until each status is current.
CURRENT_TIMEOUT = 5 * sy.TimeSpan.SECOND
DRAIN_TIMEOUT = 1 * sy.TimeSpan.MINUTE
POLL_INTERVAL = 100 * sy.TimeSpan.MILLISECOND


type Text = tuple[str, str]
"""The variant and the message of a status."""

CONNECTED: Text = ("success", "Server connected")
UNREACHABLE: Text = ("warning", "Failed to reach server")
# The statuses of the tasks after the outage. The other tasks scan at the default rate,
# so the text of their statuses can be older than CURRENT_TIMEOUT.
TASK_TEXT: dict[str, Text] = {
    RETURNED: ("success", "Task running"),
    LOST: ("warning", "Failed to read data"),
    "Modbus Scanner": ("success", "Scan task running"),
}


def _check[D](
    what: str, status: sy.Status[D] | None, since: sy.Timestamp, want: Text | None
) -> None:
    """Checks that a status is newer than since and has the text of want, if any.

    :raises AssertionError: If it is older or has another text.
    """
    if status is None or status.time <= since:
        raise AssertionError(f"{what} has no status after {since}: {status}")
    if want is not None and (status.variant, status.message) != want:
        raise AssertionError(f"{what} is not {want}: {status}")


class _OutageStatuses(ModbusOutageCase):
    """Two Modbus servers drop during an outage and one returns, so the read task of
    each fails and one recovers. Once the Core is back, it shows what is true now for
    each task, each server, and the rack."""

    def setup(self) -> None:
        self._links = {
            name: SeverableProxy(target_host=ModbusSim.host, target_port=ModbusSim.port)
            for name in (RETURNED, LOST)
        }
        super().setup()
        self._servers = {
            name: self.core.modbus.servers.create(
                sy.modbus.server.Server(
                    name=name,
                    rack=self.rack.key,
                    connection=sy.modbus.server.TCPConnection(
                        address=net.Address(host=link.listen_host, port=link.port)
                    ),
                )
            ).key
            for name, link in self._links.items()
        }
        self._set_scan_rate()

    def _set_scan_rate(self) -> None:
        (scanner,) = self.core.tasks.retrieve(rack=self.rack.key, type=[SCANNER_TYPE])
        scanner.config = {**scanner.config, "rate": float(SCAN_RATE)}
        self.core.tasks.configure(scanner)
        scanner.execute_command_sync("start")

    def _start_read(self, name: str) -> sy.task.Key:
        index = create_time_index(self.core, f"{name}_time")
        channel = self.core.channels.create(
            name=name, data_type=sy.DataType.UINT8, index=index.key
        )
        task = self.core.tasks.configure(
            sy.modbus.ReadTask(
                name=name,
                device=self._servers[name],
                sample_rate=SAMPLE_RATE,
                stream_rate=STREAM_RATE,
                channels=[
                    sy.modbus.InputRegisterReadChannel(
                        channel=channel.key, address=0, data_type=sy.DataType.UINT8
                    )
                ],
            )
        )
        start = sy.Timestamp.now()
        task.start()
        wait.samples(
            self.core, name, WARM_UP_SAMPLES, since=start, timeout=STATUS_TIMEOUT
        )
        return task.key

    def _drop(self, name: str) -> None:
        """Drops a server and waits until the Driver logs a failed read of its task."""
        log = self.results_dir / "driver.log"
        logged = log.stat().st_size
        self._links[name].sever()

        def check() -> None:
            if f"{name}: [".encode() not in log.read_bytes()[logged:]:
                raise AssertionError(f"The task {name} did not fail")

        eventually(check, CHANGE_TIMEOUT, POLL_INTERVAL)

    def _change_servers(self) -> None:
        self._drop(RETURNED)
        self._drop(LOST)
        link = self._links[RETURNED]
        self._restored = sy.Timestamp.now()
        dropped_at = link.replies
        link.restore()

        def check() -> None:
            if link.replies < dropped_at + RECOVERED_REPLIES:
                raise AssertionError(f"The task {RETURNED} did not recover")

        eventually(check, CHANGE_TIMEOUT, POLL_INTERVAL)
        self._changed = sy.Timestamp.now()

    def _check_servers(self, since: sy.Timestamp, want: dict[str, Text]) -> None:
        for name, text in want.items():
            status = self.core.modbus.servers.retrieve(
                self._servers[name], include_status=True
            ).status
            _check(f"The server {name}", status, since, text)

    def _running(self) -> dict[sy.task.Key, sy.Task]:
        tasks = self.core.tasks.retrieve(rack=self.rack.key, include_status=True)
        return {
            t.key: t for t in tasks if t.status is not None and is_running(t.status)
        }

    def run(self) -> None:
        reads = {self._start_read(name): name for name in self._servers}
        eventually(
            lambda: self._check_servers(
                sy.Timestamp(0), {RETURNED: CONNECTED, LOST: CONNECTED}
            ),
            STATUS_TIMEOUT,
            POLL_INTERVAL,
        )
        before = self._running()
        assert reads.keys() < before.keys()

        outage = self.outage(sy.TimeSpan(0), during=self._change_servers)

        # The Driver can send a status before the case sees that the Core is back, so a
        # current status is one from after the last change, not after outage.end.
        def check() -> None:
            rack = self.core.racks.retrieve(self.rack.key, include_status=True)
            _check(
                "The rack", rack.status, self._changed, ("success", "Driver is running")
            )
            self._check_servers(self._changed, {RETURNED: CONNECTED, LOST: UNREACHABLE})
            after = self._running()
            for key, task in before.items():
                if key not in after:
                    raise AssertionError(f"The task {task.name} does not run")
                want = TASK_TEXT.get(task.name)
                _check(f"The task {task.name}", after[key].status, self._changed, want)

        eventually(check, CURRENT_TIMEOUT, POLL_INTERVAL)
        took = sy.Timestamp.now() - outage.end
        self.log(f"Each status was current {took} after the Core returned")
        if took > CURRENT_TIMEOUT:
            raise AssertionError(f"The statuses took {took}, over {CURRENT_TIMEOUT}")

        def check_recovery() -> None:
            window = sy.TimeRange(self._restored, self._changed)
            if len(self.core.read(window, RETURNED)) == 0:
                raise AssertionError(f"{RETURNED} has no samples in {window}")

        eventually(check_recovery, DRAIN_TIMEOUT)

    def teardown(self) -> None:
        try:
            super().teardown()
        finally:
            for name, link in self._links.items():
                with self._try_to(f"close the link of {name}"):
                    link.close()


class OutageStatusesRestart(_OutageStatuses):
    fault = Fault.RESTART


class OutageStatusesKill(_OutageStatuses):
    fault = Fault.KILL


class OutageStatusesStall(_OutageStatuses):
    fault = Fault.STALL
