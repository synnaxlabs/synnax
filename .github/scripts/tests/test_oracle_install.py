#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
import time
from collections.abc import Callable, Iterator
from pathlib import Path

import pytest
from scripts_common import stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[3] / "oracle" / "install.sh"

# Notes the temp logs that exist while it builds in $LOGS, marks the start and the end
# of the build in $MARKS, holds the build for $HOLD seconds, and makes the binary.
GO = """#!/usr/bin/env bash
case $1 in
    version) echo "go version go1.0.0 test/test" ;;
    build)
        ls "$ORACLE_INSTALL_TMPDIR" | grep -vx 'oracle-install[.]lock' >> "$LOGS"
        echo "$INSTALL_NAME start" >> "$MARKS"
        sleep "$HOLD"
        echo "$INSTALL_NAME end" >> "$MARKS"
        while [[ $1 != -o ]]; do shift; done
        touch "$2"
        ;;
esac
"""

# Acts like macOS mktemp on every host: fills only trailing X's, so another template
# names one literal file, and fails when the file exists.
MKTEMP = """#!/usr/bin/env bash
stem=$1 suffix=""
while [[ $stem == *X ]]; do
    stem=${stem%X}
    suffix+=$((RANDOM % 10))
done
if ! (set -o noclobber && : > "$stem$suffix") 2> /dev/null; then
    echo "mktemp: mkstemp failed on $stem$suffix: File exists" >&2
    exit 1
fi
echo "$stem$suffix"
"""

# Logs each wait, then waits.
SLEEP = """#!/usr/bin/env bash
echo "$*" >> "$SLEEPS"
exec /bin/sleep "$@"
"""


def finish(install: subprocess.Popen[str]) -> subprocess.CompletedProcess[str]:
    stdout, stderr = install.communicate(timeout=30)
    return subprocess.CompletedProcess(install.args, install.returncode, stdout, stderr)


def dead_pid() -> int:
    process = subprocess.Popen(["true"])
    process.wait()
    return process.pid


def wait_until(condition: Callable[[], bool]) -> None:
    deadline = time.monotonic() + 10
    while not condition():
        assert time.monotonic() < deadline
        time.sleep(0.05)


def one_at_a_time(marks: list[str]) -> list[str]:
    """Returns the names of the builds in the order they ran, and fails when two builds
    overlap."""
    order = [mark.split()[0] for mark in marks[::2]]
    assert marks == [f"{name} {edge}" for name in order for edge in ("start", "end")]
    return order


class Harness:
    """Stubs of go, mktemp, and sleep first on PATH, and a temporary directory for the
    lock and the temp logs of each install."""

    def __init__(self, path: Path) -> None:
        stubs = {"go": GO, "mktemp": MKTEMP, "sleep": SLEEP}
        bin_dir = write_stubs(path / "bin", stubs)
        self.path = path
        self.tmp = path / "tmp"
        self.tmp.mkdir()
        self.lock = self.tmp / "oracle-install.lock"
        self.takeover = self.tmp / "oracle-install.takeover"
        self.marks_file = path / "marks"
        self.logs_file = path / "logs"
        self.sleeps_file = path / "sleeps"
        self.env = stub_env(
            bin_dir,
            ORACLE_INSTALL_TMPDIR=str(self.tmp),
            MARKS=str(self.marks_file),
            LOGS=str(self.logs_file),
            SLEEPS=str(self.sleeps_file),
        )
        self.processes: list[subprocess.Popen[str]] = []

    def start(
        self, name: str, *, hold: float = 0, timeout: int | None = None
    ) -> subprocess.Popen[str]:
        env = {**self.env, "INSTALL_NAME": name, "HOLD": str(hold)}
        if timeout is not None:
            env["ORACLE_INSTALL_LOCK_TIMEOUT"] = str(timeout)
        args = ["--cli-only", "--no-path", "--install-dir", str(self.path / "out")]
        install = subprocess.Popen(
            [str(SCRIPT), *args],
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        self.processes.append(install)
        return install

    def run(
        self, name: str, *, timeout: int | None = None
    ) -> subprocess.CompletedProcess[str]:
        return finish(self.start(name, timeout=timeout))

    def holder(self) -> int:
        """Starts a process that stands in for an install that holds the lock, and
        returns its PID."""
        process = subprocess.Popen(["sleep", "60"], text=True)
        self.processes.append(process)
        return process.pid

    def hold_lock(self, pid: int) -> None:
        """Writes pid to the lock in one step, as a new holder does."""
        staged = self.path / "lock"
        staged.write_text(f"{pid}\n")
        staged.replace(self.lock)

    def marks(self) -> list[str]:
        if not self.marks_file.exists():
            return []
        return self.marks_file.read_text().splitlines()

    def logs(self) -> list[str]:
        return self.logs_file.read_text().splitlines()

    def sleeps(self) -> list[str]:
        return self.sleeps_file.read_text().splitlines()

    def close(self) -> None:
        for process in self.processes:
            process.kill()
            process.communicate()


@pytest.fixture
def harness(tmp_path: Path) -> Iterator[Harness]:
    harness = Harness(tmp_path)
    yield harness
    harness.close()


class TestLock:
    def test_takes_over_a_stale_lock_at_once(self, harness: Harness) -> None:
        harness.hold_lock(dead_pid())
        result = harness.run("A")
        assert result.returncode == 0, result.stdout
        assert harness.marks() == ["A start", "A end"]
        assert "1" not in harness.sleeps()
        assert not harness.lock.exists()
        assert not harness.takeover.exists()

    def test_waits_for_a_running_install_then_runs(self, harness: Harness) -> None:
        first = harness.start("A", hold=1.5)
        wait_until(lambda: harness.marks() == ["A start"])
        second = harness.run("B")
        assert finish(first).returncode == 0
        assert second.returncode == 0, second.stdout
        assert f"Waiting for install PID {first.pid}" in second.stdout
        assert harness.marks() == ["A start", "A end", "B start", "B end"]
        assert not harness.lock.exists()

    @pytest.mark.parametrize("stale", [False, True], ids=["no lock", "stale lock"])
    def test_runs_installs_that_start_at_once_one_at_a_time(
        self, harness: Harness, stale: bool
    ) -> None:
        if stale:
            harness.hold_lock(dead_pid())
        installs = [harness.start(name, hold=0.3) for name in "ABCD"]
        for result in map(finish, installs):
            assert result.returncode == 0, result.stdout
        assert sorted(one_at_a_time(harness.marks())) == list("ABCD")
        assert not harness.lock.exists()
        assert not harness.takeover.exists()

    def test_stops_at_the_timeout_and_keeps_the_lock_of_the_holder(
        self, harness: Harness
    ) -> None:
        holder = harness.holder()
        harness.hold_lock(holder)
        result = harness.run("B", timeout=1)
        assert result.returncode == 1
        assert "Timed out after 1s waiting for another installation" in result.stdout
        assert harness.lock.read_text() == f"{holder}\n"
        assert not harness.takeover.exists()
        assert harness.marks() == []

    def test_restarts_the_timeout_when_another_install_takes_the_lock(
        self, harness: Harness
    ) -> None:
        harness.hold_lock(harness.holder())
        waiter = harness.start("B", timeout=3)
        # Eight holders keep the lock for 4 s in all, longer than the timeout, but each
        # keeps it for only 0.5 s.
        for _ in range(8):
            time.sleep(0.5)
            harness.hold_lock(harness.holder())
        harness.lock.unlink()
        result = finish(waiter)
        assert result.returncode == 0, result.stdout
        assert harness.marks() == ["B start", "B end"]

    def test_does_not_take_over_an_empty_lock(self, harness: Harness) -> None:
        harness.lock.touch()
        result = harness.run("B", timeout=1)
        assert result.returncode == 1
        assert "Timed out after 1s waiting for another installation" in result.stdout
        assert harness.lock.read_text() == ""
        assert harness.marks() == []


class TestRelease:
    def test_keeps_the_lock_files_of_another_install(self, harness: Harness) -> None:
        holder = harness.holder()
        harness.hold_lock(holder)
        harness.takeover.write_text(f"{holder}\n")
        result = subprocess.run(
            [str(SCRIPT), "--help"], env=harness.env, capture_output=True, text=True
        )
        assert result.returncode == 0, result.stdout
        assert harness.lock.read_text() == f"{holder}\n"
        assert harness.takeover.read_text() == f"{holder}\n"


class TestTempLogs:
    def test_writes_the_log_of_each_install_to_a_new_file(
        self, harness: Harness
    ) -> None:
        assert harness.run("A").returncode == 0
        assert harness.run("B").returncode == 0
        first, second = harness.logs()
        assert first != second
        assert list(harness.tmp.iterdir()) == []
