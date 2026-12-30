#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import signal
import socket
import sys
from pathlib import Path

import psutil
import pytest

from framework import cores
from framework.models import SynnaxConnection

pytestmark = pytest.mark.skipif(
    sys.platform == "win32", reason="the fake Core is a POSIX script"
)

# Prints its arguments, then the license and ready lines unless told otherwise, and
# runs until interrupted. With FAKE_CORE_CHILD, it starts a child as its Driver. A
# launch on a data directory that it used before holds back its ready line for a second.
FAKE_CORE = """#!/usr/bin/env python3
import os
import signal
import subprocess
import sys
import time

print(" ".join(sys.argv[1:]), flush=True)
if os.environ.get("FAKE_CORE_EXIT"):
    sys.exit(3)
data = sys.argv[sys.argv.index("-d") + 1]
if os.environ.get("FAKE_CORE_CHILD"):
    # A child in its own process group, as the embedded Driver is.
    child = subprocess.Popen(
        [sys.executable, "-c", "import time; time.sleep(60)"], start_new_session=True
    )
    with open(os.path.join(data, "child"), "w") as f:
        f.write(str(child.pid))
launched = os.path.join(data, "launched")
if os.path.exists(launched):
    time.sleep(1)
open(launched, "w").close()
if not os.environ.get("FAKE_CORE_UNLICENSED"):
    print("license active", flush=True)
print("Synnax is running and available at here", flush=True)
signal.signal(signal.SIGINT, lambda *_: sys.exit(0))
while True:
    time.sleep(0.1)
"""


@pytest.fixture
def binary(tmp_path: Path) -> Path:
    path = tmp_path / "synnax"
    path.write_text(FAKE_CORE)
    path.chmod(0o755)
    return path


def free(port: int) -> bool:
    try:
        with socket.create_connection(("localhost", port), timeout=0.2):
            return False
    except OSError:
        return True


@pytest.fixture
def first_port() -> int:
    """A port with nothing listening on the next two ports."""
    return next(p for p in range(19300, 19400, 3) if free(p + 1) and free(p + 2))


class TestStart:
    def test_start_and_stop(
        self, binary: Path, first_port: int, tmp_path: Path
    ) -> None:
        """Should start Cores on the ports after the first, each with its own secrets
        folder and NI off, and stop them."""
        first = SynnaxConnection(port=first_port)
        processes = cores.start(
            binary=binary, first=first, count=2, log_dir=tmp_path / "cores"
        )
        try:
            ports = [p.core.connection.port for p in processes]
            assert ports == [first_port + 1, first_port + 2]
            log = processes[0].core.log_path.read_text()
            assert f"-l localhost:{first_port + 1}" in log
            assert "--username synnax --password synnax-test-password" in log
            assert "--disable-integrations ni" in log
            secrets = processes[0]._data / "secrets"
            assert secrets.is_dir()
            assert f"--secrets-dir {secrets}" in log
        finally:
            cores.stop(processes)
        assert all(p._popen.returncode == 0 for p in processes)

    def test_port_taken(self, binary: Path, first_port: int, tmp_path: Path) -> None:
        """Should refuse to start when a Core's port is taken."""
        with socket.socket() as s:
            s.bind(("localhost", first_port + 1))
            s.listen()
            with pytest.raises(RuntimeError, match=f"Port {first_port + 1}"):
                cores.start(
                    binary=binary,
                    first=SynnaxConnection(port=first_port),
                    count=1,
                    log_dir=tmp_path,
                )

    def test_core_exits(
        self,
        binary: Path,
        first_port: int,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should raise with the log path when a Core exits before it runs."""
        monkeypatch.setenv("FAKE_CORE_EXIT", "1")
        with pytest.raises(RuntimeError, match="exited with code 3"):
            cores.start(
                binary=binary,
                first=SynnaxConnection(port=first_port),
                count=1,
                log_dir=tmp_path,
            )

    def test_login(self, binary: Path, first_port: int, tmp_path: Path) -> None:
        """Should start each Core with the first Core's login."""
        first = SynnaxConnection(port=first_port, username="admin", password="pw")
        processes = cores.start(binary=binary, first=first, count=1, log_dir=tmp_path)
        try:
            log = processes[0].core.log_path.read_text()
            assert "--username admin --password pw" in log
            assert processes[0].core.connection.username == "admin"
        finally:
            cores.stop(processes)

    def test_unlicensed(
        self,
        binary: Path,
        first_port: int,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should raise when a Core runs without a license."""
        monkeypatch.setenv("FAKE_CORE_UNLICENSED", "1")
        with pytest.raises(RuntimeError, match="has no active license"):
            cores.start(
                binary=binary,
                first=SynnaxConnection(port=first_port),
                count=1,
                log_dir=tmp_path,
            )

    def test_secure(self, binary: Path, first_port: int, tmp_path: Path) -> None:
        """Should refuse to start Cores beside a secure Core."""
        with pytest.raises(ValueError, match="cannot test a secure Core"):
            cores.start(
                binary=binary,
                first=SynnaxConnection(port=first_port, secure=True),
                count=1,
                log_dir=tmp_path,
            )


class TestStartIsolated:
    def test_start(self, binary: Path, tmp_path: Path) -> None:
        """Should start a persisted Core with no Driver on a free local port, with the
        login of the given connection and no TLS."""
        login = SynnaxConnection(username="admin", password="pw", secure=True)
        process = cores.start_isolated(
            binary=binary, login=login, log_path=tmp_path / "core.log"
        )
        try:
            connection = process.core.connection
            assert connection.server_address == "localhost"
            assert not connection.secure
            log = process.core.log_path.read_text()
            assert f"-l localhost:{connection.port}" in log
            assert "--username admin --password pw" in log
            assert "--no-driver" in log
            assert " -m" not in log
        finally:
            cores.stop([process])

    def test_driver(self, binary: Path, tmp_path: Path) -> None:
        """Should start a Core with its Driver when asked to."""
        process = cores.start_isolated(
            binary=binary,
            login=SynnaxConnection(),
            log_path=tmp_path / "core.log",
            driver_disabled=False,
        )
        try:
            assert "--no-driver" not in process.core.log_path.read_text()
        finally:
            cores.stop([process])

    def test_samples(self, binary: Path, tmp_path: Path) -> None:
        """Should keep the samples in the given folder, and leave it after a stop."""
        samples = tmp_path / "samples"
        samples.mkdir()
        process = cores.start_isolated(
            binary=binary,
            login=SynnaxConnection(),
            log_path=tmp_path / "core.log",
            samples=samples,
        )
        (process._data / "cesium" / "1.seg").touch()
        cores.stop([process])
        assert not process._data.exists()
        assert (samples / "1.seg").exists()

    def test_not_ready(
        self, binary: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should stop the Core and raise when it does not become ready."""
        monkeypatch.setenv("FAKE_CORE_UNLICENSED", "1")
        stopped: list[cores.Process] = []
        stop = cores.stop

        def record(processes: list[cores.Process]) -> None:
            stopped.extend(processes)
            stop(processes)

        monkeypatch.setattr(cores, "stop", record)
        with pytest.raises(RuntimeError, match="has no active license"):
            cores.start_isolated(
                binary=binary, login=SynnaxConnection(), log_path=tmp_path / "c.log"
            )
        assert len(stopped) == 1
        assert stopped[0]._popen.returncode is not None


class TestProcess:
    def test_restart(self, binary: Path, first_port: int, tmp_path: Path) -> None:
        """Should start the Core again with the same arguments and data, and wait
        for its new ready line."""
        core = cores.Core(
            connection=SynnaxConnection(port=first_port),
            log_path=tmp_path / "core.log",
        )
        process = cores.Process(
            binary=binary, core=core, persisted=True, driver_disabled=True
        )
        try:
            process.wait_ready()
            first = process._popen
            process.restart()
            assert first.returncode == 0
            assert process._popen.poll() is None
            lines = core.log_path.read_text().splitlines()
            args = [line for line in lines if line.startswith("start")]
            assert len(args) == 2
            assert args[0] == args[1]
            assert lines.count("Synnax is running and available at here") == 2
            assert "--no-driver" in args[0]
            assert " -m" not in args[0]
        finally:
            cores.stop([process])

    def test_stop_and_start(
        self, binary: Path, first_port: int, tmp_path: Path
    ) -> None:
        """Should keep the data directory and the log from stop to start."""
        process = self._process(binary, first_port, tmp_path)
        try:
            process.stop()
            assert process._popen.returncode == 0
            assert (process._data / "launched").exists()
            process.start()
            assert process._popen.poll() is None
            log = process.core.log_path.read_text()
            assert log.count("Synnax is running and available at here") == 2
        finally:
            cores.stop([process])

    def test_kill(self, binary: Path, first_port: int, tmp_path: Path) -> None:
        """Should kill the Core with no clean close and keep its data directory."""
        process = self._process(binary, first_port, tmp_path)
        try:
            process.kill()
            assert process._popen.returncode == -signal.SIGKILL
            assert (process._data / "launched").exists()
            process.start()
            assert process._popen.poll() is None
        finally:
            cores.stop([process])

    def test_kill_driver(
        self,
        binary: Path,
        first_port: int,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should kill the embedded Driver with the Core."""
        monkeypatch.setenv("FAKE_CORE_CHILD", "1")
        process = self._process(binary, first_port, tmp_path)
        try:
            child = int((process._data / "child").read_text())
            assert psutil.pid_exists(child)
            process.kill()
            assert not psutil.pid_exists(child)
        finally:
            cores.stop([process])

    def test_start_binary(self, binary: Path, first_port: int, tmp_path: Path) -> None:
        """Should start another binary on the same data directory."""
        process = self._process(binary, first_port, tmp_path)
        other = tmp_path / "synnax-next"
        other.write_text(FAKE_CORE.replace("import os", "import os\nprint('next')"))
        other.chmod(0o755)
        try:
            process.stop()
            process.start(binary=other)
            log = process.core.log_path.read_text().splitlines()
            assert "next" in log
            args = [line for line in log if line.startswith("start")]
            assert args[0] == args[1]
            process.restart()
            assert process.core.log_path.read_text().splitlines().count("next") == 2
        finally:
            cores.stop([process])

    def test_start_running(self, binary: Path, first_port: int, tmp_path: Path) -> None:
        """Should refuse to start a Core that still runs."""
        process = self._process(binary, first_port, tmp_path)
        try:
            with pytest.raises(RuntimeError, match="is still running"):
                process.start()
        finally:
            cores.stop([process])

    @staticmethod
    def _process(binary: Path, port: int, tmp_path: Path) -> cores.Process:
        core = cores.Core(
            connection=SynnaxConnection(port=port), log_path=tmp_path / "core.log"
        )
        process = cores.Process(binary=binary, core=core, persisted=True)
        process.wait_ready()
        return process
