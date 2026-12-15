#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pathlib

import pytest

from tests.hitl.sched_trace import SchedTrace


class _Machine:
    """Answers the commands of a trace as a machine that booted 100.5 s ago, and keeps
    them."""

    def __init__(self) -> None:
        self.commands: list[str] = []

    def ssh(self, command: str) -> str:
        self.commands.append(command)
        return "100.50 900.00\n" if "/proc/uptime" in command else ""

    def fetch(self, source: str, dest: pathlib.Path) -> None:
        dest.write_text(source)


class TestSchedTrace:
    def test_should_save_the_seconds_before_the_freeze(
        self, tmp_path: pathlib.Path
    ) -> None:
        machine = _Machine()
        trace = SchedTrace(machine.ssh, machine.fetch)
        trace.start()
        trace.freeze()
        path = trace.save(tmp_path, "high_10000hz")
        assert path == tmp_path / "sched-trace-high_10000hz-100.txt.gz"
        assert path.exists()
        assert any("since=98.50" in command for command in machine.commands)

    def test_should_record_again_after_a_save(self, tmp_path: pathlib.Path) -> None:
        machine = _Machine()
        trace = SchedTrace(machine.ssh, machine.fetch)
        trace.freeze()
        trace.save(tmp_path, "high_10000hz")
        assert not trace.frozen
        assert "echo 1 > " in machine.commands[-1]

    def test_should_not_save_a_trace_that_still_records(
        self, tmp_path: pathlib.Path
    ) -> None:
        machine = _Machine()
        with pytest.raises(RuntimeError, match="Freeze the trace"):
            SchedTrace(machine.ssh, machine.fetch).save(tmp_path, "high_10000hz")

    def test_should_record_again_after_a_failed_save(
        self, tmp_path: pathlib.Path
    ) -> None:
        machine = _Machine()

        def lose_connection(source: str, dest: pathlib.Path) -> None:
            raise RuntimeError("scp exited with code 255")

        trace = SchedTrace(machine.ssh, lose_connection)
        trace.freeze()
        with pytest.raises(RuntimeError, match="scp exited"):
            trace.save(tmp_path, "high_10000hz")
        assert not trace.frozen
        assert "echo 1 > " in machine.commands[-1]
