#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import signal
import subprocess
import sys
import time
from collections.abc import Iterator
from pathlib import Path
from typing import Any

import pytest
from scripts_common import stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "hitl_load_guard.sh"

# Fails for a slot named in $HELD, as flock -n does for a slot a job holds.
FLOCK = """#!/usr/bin/env bash
[ -e "$HELD/$(basename "$2")" ] && exit 1
exit 0
"""
PGREP = """#!/usr/bin/env bash
printf '%s' "$PGREP_OUT"
"""
FUSER = """#!/usr/bin/env bash
echo "$1:" >&2
printf ' %s' $FUSER_OUT
"""
# Answers the freeze, which asks for the age, with a line for each ID.
PS = """#!/usr/bin/env bash
if [[ $2 == *etimes* ]]; then
    for pid in ${4//,/ }; do cat "$HITL_GUARD_PROC/$pid/ps"; done
else
    echo "$4 S process-$4"
fi
"""
TOP = """#!/usr/bin/env bash
printf '%s\\n' "$TOP_OUT"
"""


def top_sample(*rows: tuple[int, str, float]) -> str:
    """Returns one sample of top with a process for each ID, state, and CPU use."""
    header = "PID USER PR NI VIRT RES SHR S %CPU %MEM TIME+ COMMAND"
    return "\n".join(
        [
            "top - 07:20:00 up 1 day",
            header,
            *(
                f"{pid} me 20 0 1 1 1 {state} {cpu} 0.1 0:01.00 process-{pid}"
                for pid, state, cpu in rows
            ),
        ]
    )


class Harness:
    """A factory-bench directory with three free slots, a load file, and stub flock,
    pgrep, fuser, ps, and top first on PATH."""

    def __init__(self, path: Path) -> None:
        bin_dir = write_stubs(
            path / "bin",
            {"flock": FLOCK, "pgrep": PGREP, "fuser": FUSER, "ps": PS, "top": TOP},
        )
        self.dir = path / "factory-bench"
        (self.dir / "slots").mkdir(parents=True)
        for slot in ("1", "2", "3"):
            (self.dir / "slots" / slot).touch()
        self.held = path / "held"
        self.held.mkdir()
        self.loadavg = path / "loadavg"
        self.set_load("0.50")
        self.pause_file = self.dir / "hitl.pause"
        self.proc = path / "proc"
        self.proc.mkdir()
        self.processes: list[subprocess.Popen[bytes]] = []
        self.env = stub_env(
            bin_dir,
            HELD=str(self.held),
            PGREP_OUT="",
            FUSER_OUT="",
            TOP_OUT="",
            HITL_GUARD_DIR=str(self.dir),
            HITL_GUARD_LOADAVG=str(self.loadavg),
            HITL_GUARD_PROC=str(self.proc),
            HITL_GUARD_INTERVAL="0.1",
            HITL_GUARD_FREEZE_INTERVAL="0.1",
            SSH_CONNECTION="10.0.0.1 50000 10.0.0.9 22",
            # Longer than a test, so no timer removes a pause while one runs.
            HITL_GUARD_EXPIRY="60",
        )

    def set_load(self, load: str) -> None:
        self.loadavg.write_text(f"{load} 1.00 1.00 1/100 1234\n")

    def hold(self, slot: str) -> None:
        (self.held / slot).touch()

    def start(
        self,
        client: str | None,
        name: str = "go",
        *,
        age: int = 60,
        stat: str = "S",
        exe: str = "/usr/bin/go",
        cwd: str = "/home/me",
        parent: int = 1,
    ) -> int:
        """Starts a process that the SSH login from client, if any, owns."""
        process = subprocess.Popen(["sleep", "60"])
        self.processes.append(process)
        entry = self.proc / str(process.pid)
        entry.mkdir()
        login = f"SSH_CONNECTION={client} 40000 10.0.0.9 22\0" if client else ""
        (entry / "environ").write_text(f"TOKEN=hidden\0{login}HOME=/home/me\0")
        (entry / "ps").write_text(f"{process.pid} {age} {stat} {name}\n")
        (entry / "exe").symlink_to(exe)
        (entry / "cwd").symlink_to(cwd)
        # The parent is field 4, and the start is field 22.
        fields = " ".join(["S", str(parent), *["0"] * 17, "100", "0"])
        (entry / "stat").write_text(f"{process.pid} (a (b) c) {fields}\n")
        return process.pid

    def wait_for(self, pid: int, *, stopped: bool) -> None:
        """Waits until the process is stopped, or until it runs."""
        deadline = time.monotonic() + 10
        while is_stopped(pid) != stopped:
            assert time.monotonic() < deadline, f"stopped is not {stopped}"
            time.sleep(0.05)

    def wait_continued(self, pid: int) -> None:
        """Waits until the process was stopped and then continued. The kernel keeps the
        news, so a short stop counts too."""
        deadline = time.monotonic() + 10
        while os.waitpid(pid, os.WCONTINUED | os.WNOHANG)[0] != pid:
            assert time.monotonic() < deadline, "the process did not continue"
            time.sleep(0.05)

    def run(self, *args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), *args],
            env=self.env,
            capture_output=True,
            text=True,
            timeout=30,
        )


def is_stopped(pid: int) -> bool:
    ps = subprocess.run(
        ["ps", "-o", "stat=", "-p", str(pid)], capture_output=True, text=True
    )
    return ps.stdout.strip().startswith("T")


@pytest.fixture
def harness(tmp_path: Path) -> Iterator[Harness]:
    harness = Harness(tmp_path)
    yield harness
    # The loop of a freeze ends with its pause.
    harness.pause_file.unlink(missing_ok=True)
    for process in harness.processes:
        process.kill()
        process.wait()


class TestPause:
    def test_writes_the_id_to_the_pause_file(self, harness: Harness) -> None:
        result = harness.run("pause", "42-1")
        assert result.returncode == 0, result.stderr
        assert harness.pause_file.read_text() == "42-1\n"

    def test_replaces_a_pause_that_no_run_removed(self, harness: Harness) -> None:
        harness.pause_file.write_text("41-1\n")
        result = harness.run("pause", "42-1")
        assert result.returncode == 0, result.stderr
        assert harness.pause_file.read_text() == "42-1\n"
        assert "41-1" in result.stdout

    def test_removes_the_pause_after_it_expires(self, harness: Harness) -> None:
        harness.env["HITL_GUARD_EXPIRY"] = "0"
        assert harness.run("pause", "42-1").returncode == 0
        deadline = time.monotonic() + 10
        while harness.pause_file.exists() and time.monotonic() < deadline:
            time.sleep(0.05)
        assert not harness.pause_file.exists()

    def test_does_nothing_without_factory_bench(
        self, harness: Harness, tmp_path: Path
    ) -> None:
        harness.env["HITL_GUARD_DIR"] = str(tmp_path / "missing")
        result = harness.run("pause", "42-1")
        assert result.returncode == 0, result.stderr
        assert not (tmp_path / "missing").exists()


@pytest.mark.skipif(sys.platform != "linux", reason="needs the grep of server-2")
class TestFreeze:
    def test_stops_the_processes_of_other_logins_until_the_release(
        self, harness: Harness
    ) -> None:
        build = harness.start("10.0.0.2")
        test = harness.start("10.0.0.1")
        service = harness.start(None)
        harness.run("pause", "42-1")
        result = harness.run("freeze", "42-1")
        assert result.returncode == 0, result.stderr
        assert "Stopped 1 processes until run 42-1 ends: 1 go" in result.stdout
        harness.wait_for(build, stopped=True)
        assert not any(map(is_stopped, (test, service)))
        harness.run("release", "42-1")
        harness.wait_for(build, stopped=False)

    @pytest.mark.parametrize(
        "process",
        [
            {"name": "vim", "stat": "Sl+"},
            {"name": "tmux: server"},
            {"name": "rsync"},
            {"name": "run_slot.sh", "exe": "/usr/bin/bash"},
            {"name": "node", "exe": "/home/me/.vscode-server/bin/node"},
        ],
    )
    def test_leaves_a_session_alone(
        self, harness: Harness, process: dict[str, Any]
    ) -> None:
        session = harness.start("10.0.0.2", **process)
        build = harness.start("10.0.0.2")
        harness.run("pause", "42-1")
        harness.run("freeze", "42-1")
        harness.wait_for(build, stopped=True)
        assert not is_stopped(session)

    def test_stops_only_the_builds_of_an_editor(self, harness: Harness) -> None:
        editor = harness.start("10.0.0.2", exe="/home/me/.cursor-server/bin/node")
        shell = harness.start("10.0.0.2", exe="/usr/bin/bash", parent=editor)
        language_server = harness.start("10.0.0.2", name="clangd", parent=editor)
        build = harness.start("10.0.0.2", parent=shell)
        harness.run("pause", "42-1")
        harness.run("freeze", "42-1")
        harness.wait_for(build, stopped=True)
        assert not is_stopped(language_server)

    def test_leaves_a_factory_bench_job_alone(self, harness: Harness) -> None:
        job = harness.start("10.0.0.2", cwd=f"{harness.dir}/wt/1-2/cesium")
        build = harness.start("10.0.0.2")
        harness.run("pause", "42-1")
        harness.run("freeze", "42-1")
        harness.wait_for(build, stopped=True)
        assert not is_stopped(job)

    def test_stops_a_process_that_starts_later(self, harness: Harness) -> None:
        harness.run("pause", "42-1")
        harness.run("freeze", "42-1")
        harness.wait_for(harness.start("10.0.0.2"), stopped=True)

    def test_leaves_a_new_process_alone(self, harness: Harness) -> None:
        old = harness.start("10.0.0.2")
        new = harness.start("10.0.0.2", age=4)
        harness.run("pause", "42-1")
        harness.run("freeze", "42-1")
        harness.wait_for(old, stopped=True)
        assert not is_stopped(new)

    def test_continues_the_processes_when_the_pause_expires(
        self, harness: Harness
    ) -> None:
        build = harness.start("10.0.0.2")
        harness.run("pause", "42-1")
        harness.env["HITL_GUARD_EXPIRY"] = "1"
        harness.run("freeze", "42-1")
        harness.wait_continued(build)
        assert not is_stopped(build)

    def test_continues_no_later_process_with_the_same_id(
        self, harness: Harness
    ) -> None:
        listed, later = harness.start("10.0.0.2"), harness.start("10.0.0.2")
        for pid in (listed, later):
            os.kill(pid, signal.SIGSTOP)
            harness.wait_for(pid, stopped=True)
        # Both processes started at 100.
        (harness.dir / "hitl.frozen.42-1").write_text(
            f"{later} 99 go\n{listed} 100 go\n"
        )
        harness.run("release", "42-1")
        harness.wait_for(listed, stopped=False)
        assert is_stopped(later)

    @pytest.mark.parametrize("case", ["no pause", "no login"])
    def test_stops_nothing_without_a_pause_or_a_login(
        self, harness: Harness, case: str
    ) -> None:
        build = harness.start("10.0.0.2")
        if case == "no login":
            harness.run("pause", "42-1")
            harness.env["SSH_CONNECTION"] = ""
        result = harness.run("freeze", "42-1")
        assert result.returncode == 0, result.stderr
        assert "nothing is frozen" in result.stdout
        assert not is_stopped(build)


class TestWait:
    def test_passes_when_no_slot_is_held_and_the_load_is_low(
        self, harness: Harness
    ) -> None:
        result = harness.run("wait", "1")
        assert result.returncode == 0, result.stderr
        assert "idle" in result.stdout

    def test_fails_while_a_job_holds_a_slot(self, harness: Harness) -> None:
        harness.hold("2")
        harness.env["PGREP_OUT"] = "101 run-job a\n102 run-job b"
        result = harness.run("wait", "1")
        assert result.returncode == 1
        error = result.stdout.splitlines()[-1]
        assert error.startswith("::error title=server-2 is busy::")
        assert "slots held are: 2." in error
        assert "101 run-job a%0A102 run-job b" in error

    def test_fails_while_the_load_is_at_the_limit(self, harness: Harness) -> None:
        harness.set_load("2.00")
        result = harness.run("wait", "1")
        assert result.returncode == 1
        assert "load of server-2 is 2.00" in result.stdout
        assert "slots held are: none." in result.stdout
        assert "The factory-bench jobs:%0Anone%0A" in result.stdout

    def test_names_the_processes_that_hold_a_slot(self, harness: Harness) -> None:
        harness.hold("1")
        harness.env["FUSER_OUT"] = "201 202"
        error = harness.run("wait", "1").stdout.splitlines()[-1]
        holding = error.split("hold the slots")[1].split("The busiest")[0]
        assert "%0A201 S process-201 in " in holding
        assert "%0A202 S process-202 in " in holding

    def test_names_the_processes_that_are_busy_now(self, harness: Harness) -> None:
        harness.set_load("16.46")
        harness.env["TOP_OUT"] = "\n".join(
            [top_sample((301, "R", 99.0)), top_sample((302, "R", 88.0))]
        )
        error = harness.run("wait", "1").stdout.splitlines()[-1]
        busiest = error.split("The busiest")[1]
        assert "%0A302 R 88.0 process-302 in " in busiest
        assert "process-301" not in busiest

    def test_names_a_process_that_waits_on_a_disk(self, harness: Harness) -> None:
        harness.set_load("16.46")
        running = [(pid, "R", 50.0) for pid in range(301, 307)]
        harness.env["TOP_OUT"] = "\n".join(
            [top_sample(), top_sample(*running, (400, "D", 0.0))]
        )
        error = harness.run("wait", "1").stdout.splitlines()[-1]
        busiest = error.split("The busiest")[1]
        assert "process-305" in busiest
        assert "process-306" not in busiest
        assert "%0A400 D 0.0 process-400 in " in busiest

    def test_passes_once_the_slot_frees(self, harness: Harness) -> None:
        harness.hold("1")
        process = subprocess.Popen(
            [str(SCRIPT), "wait", "20"],
            env=harness.env,
            stdout=subprocess.PIPE,
            text=True,
        )
        assert process.stdout is not None
        assert process.stdout.readline().startswith("Waiting:")
        (harness.held / "1").unlink()
        stdout, _ = process.communicate(timeout=30)
        assert process.returncode == 0
        assert "idle" in stdout

    def test_checks_only_the_load_without_factory_bench(
        self, harness: Harness, tmp_path: Path
    ) -> None:
        harness.env["HITL_GUARD_DIR"] = str(tmp_path / "missing")
        assert harness.run("wait", "1").returncode == 0
        harness.set_load("3.10")
        assert harness.run("wait", "1").returncode == 1


class TestRelease:
    def test_removes_the_pause_of_this_run(self, harness: Harness) -> None:
        harness.run("pause", "42-1")
        result = harness.run("release", "42-1")
        assert result.returncode == 0, result.stderr
        assert not harness.pause_file.exists()

    def test_keeps_the_pause_of_another_run(self, harness: Harness) -> None:
        harness.run("pause", "43-1")
        result = harness.run("release", "42-1")
        assert result.returncode == 0, result.stderr
        assert harness.pause_file.read_text() == "43-1\n"

    def test_passes_with_no_pause(self, harness: Harness) -> None:
        assert harness.run("release", "42-1").returncode == 0


class TestUsage:
    @pytest.mark.parametrize(
        "args", [[], ["pause"], ["freeze"], ["wait"], ["wait", "soon"], ["resume"]]
    )
    def test_rejects_bad_arguments(self, harness: Harness, args: list[str]) -> None:
        assert harness.run(*args).returncode == 2
