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
from pathlib import Path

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
PS = """#!/usr/bin/env bash
echo "$4 S 97.0 process-$4"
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
        self.env = stub_env(
            bin_dir,
            HELD=str(self.held),
            PGREP_OUT="",
            FUSER_OUT="",
            TOP_OUT="",
            HITL_GUARD_DIR=str(self.dir),
            HITL_GUARD_LOADAVG=str(self.loadavg),
            HITL_GUARD_TIMEOUT="1",
            HITL_GUARD_INTERVAL="0.1",
            # Longer than a test, so no timer removes a pause while one runs.
            HITL_GUARD_EXPIRY="60",
        )

    def set_load(self, load: str) -> None:
        self.loadavg.write_text(f"{load} 1.00 1.00 1/100 1234\n")

    def hold(self, slot: str) -> None:
        (self.held / slot).touch()

    def run(self, *args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), *args],
            env=self.env,
            capture_output=True,
            text=True,
            timeout=30,
        )


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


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


class TestWait:
    def test_passes_when_no_slot_is_held_and_the_load_is_low(
        self, harness: Harness
    ) -> None:
        result = harness.run("wait")
        assert result.returncode == 0, result.stderr
        assert "idle" in result.stdout

    def test_fails_while_a_job_holds_a_slot(self, harness: Harness) -> None:
        harness.hold("2")
        harness.env["PGREP_OUT"] = "101 run-job a\n102 run-job b"
        result = harness.run("wait")
        assert result.returncode == 1
        error = result.stdout.splitlines()[-1]
        assert error.startswith("::error title=server-2 is busy::")
        assert "slots held are: 2." in error
        assert "101 run-job a%0A102 run-job b" in error

    def test_fails_while_the_load_is_at_the_limit(self, harness: Harness) -> None:
        harness.set_load("2.00")
        result = harness.run("wait")
        assert result.returncode == 1
        assert "load of server-2 is 2.00" in result.stdout
        assert "slots held are: none." in result.stdout
        assert "The factory-bench jobs:%0Anone%0A" in result.stdout

    def test_names_the_processes_that_hold_a_slot(self, harness: Harness) -> None:
        harness.hold("1")
        harness.env["FUSER_OUT"] = "201 202"
        error = harness.run("wait").stdout.splitlines()[-1]
        holding = error.split("hold the slots")[1].split("The busiest")[0]
        assert "%0A201 S 97.0 process-201 in " in holding
        assert "%0A202 S 97.0 process-202 in " in holding

    def test_names_the_processes_that_are_busy_now(self, harness: Harness) -> None:
        harness.set_load("16.46")
        harness.env["TOP_OUT"] = "\n".join(
            [top_sample((301, "R", 99.0)), top_sample((302, "R", 88.0))]
        )
        error = harness.run("wait").stdout.splitlines()[-1]
        busiest = error.split("The busiest")[1]
        assert "%0A302 R 88.0 process-302 in " in busiest
        assert "process-301" not in busiest

    def test_names_a_process_that_waits_on_a_disk(self, harness: Harness) -> None:
        harness.set_load("16.46")
        running = [(pid, "R", 50.0) for pid in range(301, 307)]
        harness.env["TOP_OUT"] = "\n".join(
            [top_sample(), top_sample(*running, (400, "D", 0.0))]
        )
        error = harness.run("wait").stdout.splitlines()[-1]
        busiest = error.split("The busiest")[1]
        assert "process-305" in busiest
        assert "process-306" not in busiest
        assert "%0A400 D 0.0 process-400 in " in busiest

    def test_passes_once_the_slot_frees(self, harness: Harness) -> None:
        harness.hold("1")
        harness.env["HITL_GUARD_TIMEOUT"] = "20"
        process = subprocess.Popen(
            [str(SCRIPT), "wait"],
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
        assert harness.run("wait").returncode == 0
        harness.set_load("3.10")
        assert harness.run("wait").returncode == 1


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
    @pytest.mark.parametrize("args", [[], ["pause"], ["wait", "1"], ["resume"]])
    def test_rejects_bad_arguments(self, harness: Harness, args: list[str]) -> None:
        assert harness.run(*args).returncode == 2
