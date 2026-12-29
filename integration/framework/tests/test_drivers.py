#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import sys
from pathlib import Path

import pytest

from framework import drivers
from framework.models import SynnaxConnection

pytestmark = pytest.mark.skipif(
    sys.platform == "win32", reason="the fake Driver is a POSIX script"
)

# Prints its arguments, then stops on a STOP line unless told to ignore it.
FAKE_DRIVER = """#!/usr/bin/env python3
import os
import sys
import time

print(" ".join(sys.argv[1:]), flush=True)
if code := os.environ.get("FAKE_DRIVER_EXIT"):
    sys.exit(int(code))
if os.environ.get("FAKE_DRIVER_DEAF"):
    while True:
        time.sleep(0.1)
for line in sys.stdin:
    if line.strip() == "STOP":
        print("stopped", flush=True)
        sys.exit(int(os.environ.get("FAKE_DRIVER_STOP", "0")))
"""


@pytest.fixture
def binary(tmp_path: Path) -> Path:
    path = tmp_path / "synnax-driver"
    path.write_text(FAKE_DRIVER)
    path.chmod(0o755)
    return path


CONNECTION = SynnaxConnection(port=9300, username="admin", password="pw")


def start(
    binary: Path,
    log_path: Path,
    stop_timeout: float = 5.0,
    connection: SynnaxConnection = CONNECTION,
) -> drivers.Process:
    return drivers.Process(
        binary=binary,
        connection=connection,
        log_path=log_path,
        stop_timeout=stop_timeout,
    )


class TestProcess:
    def test_arguments(self, binary: Path, tmp_path: Path) -> None:
        """Should start a standalone Driver against the Core with its login and NI
        off."""
        log_path = tmp_path / "logs" / "driver.log"
        process = start(binary, log_path)
        process.stop()
        args = log_path.read_text().splitlines()[0]
        assert args.startswith("start --standalone --disable-sig-stop")
        assert "--host localhost --port 9300" in args
        assert "--username admin --password pw" in args
        assert "--insecure=true" in args
        assert "--state-file " in args
        assert ("--disable-integrations ni" in args) == (sys.platform != "darwin")
        assert "--ca-cert" not in args

    def test_ca_cert(self, binary: Path, tmp_path: Path) -> None:
        """Should hand the Driver the CA certificate of a Core that uses TLS."""
        log_path = tmp_path / "driver.log"
        connection = SynnaxConnection(secure=True, ca_cert="/etc/synnax/ca.pem")
        process = start(binary, log_path, connection=connection)
        process.stop()
        args = log_path.read_text().splitlines()[0]
        assert "--insecure=false --ca-cert /etc/synnax/ca.pem" in args

    def test_config(self, binary: Path, tmp_path: Path) -> None:
        """Should pass a config file that names a secrets folder of the Driver's own,
        and remove the folder on stop."""
        log_path = tmp_path / "driver.log"
        process = start(binary, log_path)
        config = process._state / "config.json"
        secrets = Path(json.loads(config.read_text())["secrets_dir"])
        assert secrets.is_dir()
        assert secrets.parent == process._state
        process.stop()
        assert f"--config {config}" in log_path.read_text()
        assert not secrets.exists()

    def test_stop(self, binary: Path, tmp_path: Path) -> None:
        """Should ask the Driver to stop with a STOP line on stdin."""
        log_path = tmp_path / "driver.log"
        process = start(binary, log_path)
        assert process.stop() == 0
        assert "stopped" in log_path.read_text()

    def test_kill(
        self, binary: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should kill a Driver that does not stop in time."""
        monkeypatch.setenv("FAKE_DRIVER_DEAF", "1")
        process = start(binary, tmp_path / "driver.log", stop_timeout=0.2)
        assert process.stop() is None
        assert process._popen.returncode is not None
        assert process._popen.returncode < 0

    def test_exited(
        self, binary: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should stop a Driver that already exited."""
        monkeypatch.setenv("FAKE_DRIVER_EXIT", "0")
        process = start(binary, tmp_path / "driver.log")
        process._popen.wait()
        assert process.stop() == 0

    def test_crashed(
        self, binary: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should return the exit code of a Driver that crashed before the stop."""
        monkeypatch.setenv("FAKE_DRIVER_EXIT", "3")
        process = start(binary, tmp_path / "driver.log")
        process._popen.wait()
        assert process.stop() == 3

    def test_crashed_at_stop(
        self, binary: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should return the exit code of a Driver that crashes at the stop."""
        monkeypatch.setenv("FAKE_DRIVER_STOP", "3")
        process = start(binary, tmp_path / "driver.log")
        assert process.stop() == 3

    def test_crashed_before_restart(
        self, binary: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should return the exit code and the output of only the last Driver."""
        monkeypatch.setenv("FAKE_DRIVER_STOP", "3")
        process = start(binary, tmp_path / "driver.log")
        monkeypatch.delenv("FAKE_DRIVER_STOP")
        assert process.restart()
        assert process.stop() == 0
        lines = process.log().decode().splitlines()
        assert [line.split()[0] for line in lines] == ["start", "stopped"]

    def test_outage(self, binary: Path, tmp_path: Path) -> None:
        """Should write the outage settings into the config file."""
        process = drivers.Process(
            binary=binary,
            connection=CONNECTION,
            log_path=tmp_path / "driver.log",
            outage={"outbox_size": "1MiB", "outbox_max_calls": 500},
        )
        config = json.loads((process._state / "config.json").read_text())
        process.stop()
        assert config["outage"] == {"outbox_size": "1MiB", "outbox_max_calls": 500}

    def test_no_outage(self, binary: Path, tmp_path: Path) -> None:
        """Should leave the outage settings out of the config file by default."""
        process = start(binary, tmp_path / "driver.log")
        config = json.loads((process._state / "config.json").read_text())
        process.stop()
        assert "outage" not in config

    def test_restart(self, binary: Path, tmp_path: Path) -> None:
        """Should stop the Driver and start it again with the same arguments and
        state directory."""
        log_path = tmp_path / "driver.log"
        process = start(binary, log_path)
        kept = process._state / "kept"
        kept.touch()
        first = process._popen
        assert process.restart()
        try:
            assert first.returncode == 0
            assert process._popen.poll() is None
            assert kept.exists()
        finally:
            process.stop()
        lines = log_path.read_text().splitlines()
        args = [line for line in lines if line.startswith("start")]
        assert len(args) == 2
        assert args[0] == args[1]
        assert lines.count("stopped") == 2
        assert not kept.exists()

    def test_spool(self, binary: Path, tmp_path: Path) -> None:
        """Should return the bytes of the spool segments in the order of their keys,
        without the bad ones."""
        process = start(binary, tmp_path / "driver.log")
        try:
            assert process.spool() == b""
            spool = process._state / "data" / "spool"
            spool.mkdir(parents=True)
            (spool / "10.seg").write_bytes(b"new")
            (spool / "2.seg").write_bytes(b"old")
            (spool / "3.seg.bad").write_bytes(b"bad")
            # Lists but has no file, as a segment that the Driver removes meanwhile.
            (spool / "4.seg").symlink_to(spool / "gone")
            assert process.spool() == b"oldnew"
        finally:
            process.stop()

    def test_restart_killed(
        self, binary: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should tell that it killed a Driver that does not exit in time."""
        monkeypatch.setenv("FAKE_DRIVER_DEAF", "1")
        process = start(binary, tmp_path / "driver.log", stop_timeout=0.2)
        killed = not process.restart()
        process.stop()
        assert killed

    def test_restart_binary(self, binary: Path, tmp_path: Path) -> None:
        """Should start another binary on the same state directory."""
        log_path = tmp_path / "driver.log"
        other = tmp_path / "synnax-driver-next"
        other.write_text(FAKE_DRIVER.replace("import os", "import os\nprint('next')"))
        other.chmod(0o755)
        process = start(binary, log_path)
        process.restart(binary=other)
        process.stop()
        assert log_path.read_text().splitlines().count("next") == 1

    def test_stop_after_failed_restart(self, binary: Path, tmp_path: Path) -> None:
        """Should clean up on stop after a restart that failed to launch."""
        process = start(binary, tmp_path / "driver.log")
        state = process._state
        with pytest.raises(FileNotFoundError):
            process.restart(binary=tmp_path / "missing")
        process.stop()
        assert not state.exists()
