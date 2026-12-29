#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import dataclasses
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
from dataclasses import dataclass
from pathlib import Path

import psutil

from framework.models import SynnaxConnection

_READY_TIMEOUT = 60.0
_STOP_TIMEOUT = 15.0
# A Core logs this once its embedded Driver has started, with or without a license.
_READY_LINE = b"Synnax is running and available at"
# A licensed Core logs this at startup, before the ready line.
_LICENSE_LINE = b"license active"
# The folder of the data directory that holds the samples. The rest holds the metadata.
_SAMPLES_DIR = "cesium"


@dataclass(frozen=True)
class Core:
    """A Core that the conductor runs tests on, and the log it writes."""

    connection: SynnaxConnection
    log_path: Path

    @property
    def address(self) -> str:
        return f"{self.connection.server_address}:{self.connection.port}"


class Process:
    """A Core that the conductor or a test started."""

    def __init__(
        self,
        *,
        binary: Path,
        core: Core,
        persisted: bool = False,
        driver_disabled: bool = False,
        samples: Path | None = None,
    ) -> None:
        """:param persisted: Keeps the data on disk, so it outlives a restart.
        :param driver_disabled: Starts the Core without its embedded Driver.
        :param samples: The folder that takes the samples, such as one on a volume of
            its own. The caller removes it. Defaults to one in the data directory.
        """
        self.core = core
        self._data = Path(tempfile.mkdtemp(prefix="synnax-core-"))
        core.log_path.parent.mkdir(parents=True, exist_ok=True)
        self._log = open(core.log_path, "wb")
        secrets = self._data / "secrets"
        secrets.mkdir()
        if samples is not None:
            (self._data / _SAMPLES_DIR).symlink_to(samples, target_is_directory=True)
        args = [str(binary), "start", "-l", core.address, "-d", str(self._data), "-i"]
        args += ["--secrets-dir", str(secrets)]
        if not persisted:
            args.append("-m")
        if driver_disabled:
            args.append("--no-driver")
        args += ["--username", core.connection.username]
        args += ["--password", core.connection.password]
        # Only the first Core's Driver reads the NI devices.
        args += ["--disable-integrations", "ni"]
        self._args = args
        self._launch()

    def _launch(self) -> None:
        self._log_start = self.core.log_path.stat().st_size
        flags = 0
        if sys.platform == "win32":
            # Windows sends CTRL_BREAK_EVENT only to a new process group.
            flags = subprocess.CREATE_NEW_PROCESS_GROUP
        self._popen = subprocess.Popen(
            self._args, stdout=self._log, stderr=subprocess.STDOUT, creationflags=flags
        )

    def stop(self) -> None:
        """Interrupts the Core so it stops its Driver, and kills it if it does not exit
        in time. Keeps the log and the data directory for start."""
        self._interrupt()
        self._wait_exited()

    def kill(self) -> None:
        """Kills the Core and its embedded Driver with no clean close: SIGKILL, or
        TerminateProcess on Windows. Keeps the log and the data directory for start."""
        if self._popen.poll() is not None:
            return
        # The Driver runs in a process group of its own, so it outlives the Core unless
        # it is killed by itself.
        children = psutil.Process(self._popen.pid).children(recursive=True)
        self._popen.kill()
        for child in children:
            try:
                child.kill()
            except psutil.NoSuchProcess:
                pass
        self._popen.wait()
        psutil.wait_procs(children, timeout=_STOP_TIMEOUT)

    def start(self, binary: Path | None = None) -> None:
        """Starts the stopped Core on the same address and data directory, and blocks
        until it runs. A Core that is not persisted starts empty.

        :param binary: Runs another Core binary on the same data, as an upgrade does.
            Defaults to the binary that ran last.
        :raises RuntimeError: If the Core still runs, or does not start.
        """
        if self._popen.poll() is None:
            raise RuntimeError(f"Core at {self.core.address} is still running")
        if binary is not None:
            self._args[0] = str(binary)
        self._launch()
        self.wait_ready()

    def restart(self) -> None:
        """Stops the Core, then starts it again as start does.

        :raises RuntimeError: If the Core does not start again.
        """
        self.stop()
        self.start()

    def wait_ready(self) -> None:
        """Blocks until the Core and its Driver are running.

        :raises RuntimeError: If the Core exits, does not start in time, or runs
            without a license.
        """
        deadline = time.monotonic() + _READY_TIMEOUT
        while time.monotonic() < deadline:
            if self._popen.poll() is not None:
                raise RuntimeError(
                    f"Core at {self.core.address} exited with code "
                    f"{self._popen.returncode}. See {self.core.log_path}"
                )
            log = self.core.log_path.read_bytes()[self._log_start :]
            if _READY_LINE in log:
                if _LICENSE_LINE not in log:
                    raise RuntimeError(
                        f"Core at {self.core.address} has no active license, so it "
                        f"rejects API calls. Set SYNNAX_LICENSE_KEY. See "
                        f"{self.core.log_path}"
                    )
                return
            time.sleep(0.5)
        raise RuntimeError(
            f"Core at {self.core.address} did not start within {_READY_TIMEOUT}s. "
            f"See {self.core.log_path}"
        )

    def _interrupt(self) -> None:
        if self._popen.poll() is not None:
            return
        if sys.platform == "win32":
            self._popen.send_signal(signal.CTRL_BREAK_EVENT)
        else:
            self._popen.send_signal(signal.SIGINT)

    def _wait_exited(self) -> None:
        try:
            self._popen.wait(timeout=_STOP_TIMEOUT)
        except subprocess.TimeoutExpired:
            self._popen.kill()
            self._popen.wait()

    def _wait_stopped(self) -> None:
        self._wait_exited()
        self._log.close()
        shutil.rmtree(self._data, ignore_errors=True)


def start(
    *, binary: Path, first: SynnaxConnection, count: int, log_dir: Path
) -> list[Process]:
    """Starts count Cores on the ports after the first Core's port, with its login,
    and waits until each runs. Each Core keeps its data in memory.

    :raises ValueError: If the first Core is secure, as the Cores started here are
        not.
    :raises RuntimeError: If a port is taken, or a Core does not start.
    """
    if first.secure:
        raise ValueError(
            "Extra Cores run without TLS, so they cannot test a secure Core"
        )
    connections = [
        dataclasses.replace(first, port=first.port + i) for i in range(1, count + 1)
    ]
    for conn in connections:
        if _listening(conn.server_address, conn.port):
            raise RuntimeError(f"Port {conn.port} is already in use")
    processes: list[Process] = []
    try:
        for i, conn in enumerate(connections, start=1):
            core = Core(connection=conn, log_path=log_dir / f"core-{i}.log")
            processes.append(Process(binary=binary, core=core))
        for p in processes:
            p.wait_ready()
    except BaseException:
        stop(processes)
        raise
    return processes


def start_isolated(
    *,
    binary: Path,
    login: SynnaxConnection,
    log_path: Path,
    samples: Path | None = None,
    driver_disabled: bool = True,
) -> Process:
    """Starts a Core of a test's own and waits until it runs. The Core listens on a
    free local port without TLS, takes the username and password of login, and keeps its
    data on disk.

    :param samples: The folder that takes the samples, as for Process.
    :param driver_disabled: Starts the Core without its embedded Driver, as for Process.
    :raises RuntimeError: If the Core does not start.
    """
    connection = dataclasses.replace(
        login,
        server_address="localhost",
        port=_free_port(),
        secure=False,
        ca_cert=None,
    )
    core = Core(connection=connection, log_path=log_path)
    process = Process(
        binary=binary,
        core=core,
        persisted=True,
        driver_disabled=driver_disabled,
        samples=samples,
    )
    try:
        process.wait_ready()
    except BaseException:
        stop([process])
        raise
    return process


def stop(processes: list[Process]) -> None:
    """Interrupts each Core so it stops its Driver, then kills a Core that does not
    exit in time."""
    for p in processes:
        p._interrupt()
    for p in processes:
        p._wait_stopped()


def _listening(host: str, port: int) -> bool:
    try:
        with socket.create_connection((host, port), timeout=0.5):
            return True
    except OSError:
        return False


def _free_port() -> int:
    with socket.socket() as s:
        s.bind(("localhost", 0))
        return int(s.getsockname()[1])
