#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""A Driver that a test runs over SSH on another machine of the HITL station."""

import pathlib
import subprocess
import tempfile
from abc import abstractmethod

import synnax as sy
from framework.hardware_case import HardwareCase

KNOWN_HOSTS = pathlib.Path("C:/hitl/keys/known_hosts")
"""The host keys of the station's machines."""
DRIVER = "/usr/local/bin/synnax-driver"
"""Where the Driver service of a machine runs from."""

_DIR = "$HOME/hitl"
_SSH_TIMEOUT = 60
_STATUS_TIMEOUT = 60 * sy.TimeSpan.SECOND


class RemoteDriverCase(HardwareCase):
    """Runs the Driver on another machine for the length of a test.

    Setup copies the Driver into `$HOME/hitl` of the SSH user and starts it with a new
    state file, so the Driver enrolls a new rack on the Core under test. The machine
    dials the address the conductor connects to, so that address must reach the Core.
    Teardown stops the Driver, copies its log into the results, and deletes the rack.
    """

    host: str
    """The SSH destination, as user@address."""
    ssh_key: pathlib.Path
    """The key for host, which only the runner's user can read."""
    binary: pathlib.Path
    """The Driver that the workflow downloads from the build."""
    rack_name: str
    """The rack the Driver enrolls, named after the machine's hostname."""
    start_args = ""
    """Flags that start_driver adds to the start command of the Driver."""

    rack: sy.Rack
    _driver_started = False

    def setup(self) -> None:
        self.check_clock()
        self._stop_stale_drivers()
        self.ssh(f"rm -rf {_DIR} && mkdir -p {_DIR}")
        # scp does not expand $HOME. A relative scp path starts at the home directory.
        self._scp([str(self.binary), f"{self.host}:hitl/synnax-driver"])
        self.ssh(f"chmod +x {_DIR}/synnax-driver")
        self.prepare_binary()
        # wait_for_rack must find the new rack, not one that an abandoned run left.
        if stale := self.client.racks.retrieve(names=[self.rack_name]):
            self.delete_racks([rack.key for rack in stale])
        self.start_driver()
        self.rack = self.wait_for_rack("success")
        self.track_test_racks([self.rack])
        # Later setups in the chain, such as ArcCase's, deploy to the running Driver.
        super().setup()

    def _retrieve_rack(self) -> None:
        # An ArcCase later in the chain deploys to the rack that setup enrolled.
        self.log(f"Selecting rack: {self.rack.name} (key: {self.rack.key})")

    def _stop_stale_drivers(self) -> None:
        """Stops each Driver that an abandoned run left on the machine. Uninstalls the
        Driver service first, so it cannot start a Driver again."""
        self.ssh(
            f"if [ -e {DRIVER} ]; then sudo -n {DRIVER} uninstall || exit 1; fi; "
            "pkill -9 -x synnax-driver; true"
        )

    @abstractmethod
    def check_clock(self) -> None:
        """Fails the test if the machine's clock is not in sync with this one. The
        Driver stamps samples with the machine's clock."""

    def prepare_binary(self) -> None:
        """Prepares the copied Driver, at `$HOME/hitl/synnax-driver`, to start."""

    def start_driver(self) -> None:
        """Starts the Driver in the background with the state from the last start."""
        conn = self.synnax_connection
        self._driver_started = True
        # Only the Driver runs in the background, so the session ends and $! is its PID.
        self.ssh(
            f"cd {_DIR} && {{ nohup ./synnax-driver start {self.start_args} "
            f"--standalone --host {conn.server_address} --port {conn.port} "
            f"--username {conn.username} --password {conn.password} "
            f"--state-file {_DIR}/state.json --disable-stdin-stop "
            f">> driver.log 2>&1 < /dev/null & echo $! > driver.pid; }}"
        )

    def stop_driver(self) -> None:
        """Stops the Driver and waits for it to exit."""
        self.ssh(
            f"pid=$(cat {_DIR}/driver.pid) && kill $pid; "
            "for i in $(seq 50); do kill -0 $pid 2>/dev/null || exit 0; sleep 0.1; "
            "done; kill -9 $pid"
        )

    def wait_for_rack(self, variant: str) -> sy.Rack:
        """Returns the Driver's rack once its status has the variant. Success means the
        Driver is running, and a warning means the Core stopped hearing from it.

        :raises TimeoutError: If no rack reaches the variant within 60 seconds.
        """

        def reached() -> sy.Rack | None:
            for rack in self.client.racks.retrieve(
                names=[self.rack_name], include_status=True
            ):
                if rack.status is not None and rack.status.variant == variant:
                    return rack
            return None

        rack = sy.poll(reached, timeout=_STATUS_TIMEOUT, interval=0.5)
        if rack is None:
            raise TimeoutError(f"Rack {self.rack_name} did not reach {variant}")
        return rack

    def test_lifecycle(self, integration: str) -> None:
        """Checks that the rack reports the integration and the version of the embedded
        Driver, that the Core sees the Driver stop, and that the Driver keeps its rack
        when it starts again."""
        if integration not in self.rack.integrations:
            raise AssertionError(
                f"Rack {self.rack.name} reports {self.rack.integrations}, not "
                f"{integration}"
            )
        embedded = self.client.racks.retrieve_embedded_rack()
        if self.rack.version != embedded.version:
            raise AssertionError(
                f"Driver on {self.rack_name} is {self.rack.version}, but the embedded "
                f"Driver is {embedded.version}"
            )
        self.log("Testing: Core sees the Driver stop")
        self.stop_driver()
        self.wait_for_rack("warning")
        self.log("Testing: Driver keeps its rack when it starts again")
        self.start_driver()
        restarted = self.wait_for_rack("success")
        if restarted.key != self.rack.key:
            raise AssertionError(
                f"Driver enrolled rack {restarted.key} instead of {self.rack.key}"
            )

    def ssh(self, command: str) -> str:
        """Runs a shell command on the machine and returns its output.

        :raises RuntimeError: If the command fails.
        """
        # Windows OpenSSH does not exit after some commands, such as `synnax-driver
        # install`, unless their output arrives in one write.
        buffered = (
            f'out=$(mktemp) && {{ ( {command} ) > "$out" 2>&1; rc=$?; '
            'cat "$out"; rm -f "$out"; exit $rc; }'
        )
        return _run(["ssh", *self._ssh_options(), self.host, buffered])

    def teardown(self) -> None:
        try:
            # Setup can fail before it starts the Driver, such as when the machine is
            # down.
            if self._driver_started:
                with self._try_to(f"stop the Driver on {self.rack_name}"):
                    self.stop_driver()
                with self._try_to(f"copy the Driver log of {self.rack_name}"):
                    # A retry shares the results directory, so each attempt keeps its
                    # own log.
                    log = self.results_dir / f"{self.rack_name}-driver.log"
                    attempt = 1
                    while log.exists():
                        attempt += 1
                        log = (
                            self.results_dir / f"{self.rack_name}-driver-{attempt}.log"
                        )
                    self._scp([f"{self.host}:hitl/driver.log", str(log)])
            # Setup can fail before the Driver enrolls its rack.
            rack = getattr(self, "rack", None)
            if rack is not None:
                with self._try_to(f"track the devices of {self.rack_name}"):
                    self.track_test_devices(self.client.devices.retrieve(rack=rack.key))
        finally:
            super().teardown()

    def _scp(self, paths: list[str]) -> None:
        _run(["scp", "-q", *self._ssh_options(), *paths])

    def _ssh_options(self) -> list[str]:
        return [
            "-i",
            str(self.ssh_key),
            "-o",
            "IdentitiesOnly=yes",
            "-o",
            "BatchMode=yes",
            "-o",
            f"UserKnownHostsFile={KNOWN_HOSTS}",
            "-o",
            "StrictHostKeyChecking=yes",
            "-o",
            "ConnectTimeout=10",
        ]


def _run(args: list[str]) -> str:
    # Windows OpenSSH does not exit while its output is a pipe, so it writes to files.
    # Its own messages, such as the login banner of the cRIO, go to stderr.
    with (
        tempfile.TemporaryFile("w+") as output,
        tempfile.TemporaryFile("w+") as messages,
    ):
        result = subprocess.run(
            args,
            stdin=subprocess.DEVNULL,
            stdout=output,
            stderr=messages,
            timeout=_SSH_TIMEOUT,
        )
        output.seek(0)
        text = output.read()
        if result.returncode != 0:
            messages.seek(0)
            raise RuntimeError(
                f"{args[0]} exited with code {result.returncode}: {text}"
                f"{messages.read()}"
            )
        return text
