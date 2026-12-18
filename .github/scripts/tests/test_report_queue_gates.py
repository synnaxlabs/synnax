#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import shutil
import subprocess
from pathlib import Path

import pytest
from scripts_common import FakeGH

SCRIPTS = Path(__file__).resolve().parents[1]
BASE = "0123456789abcdef0123456789abcdef01234567"
OTHER = "fedcba9876543210fedcba9876543210fedcba98"


def ref(pr: int, base: str = BASE, sha: str = OTHER) -> dict[str, object]:
    """A merge queue ref of a pull request."""
    return {
        "ref": f"refs/heads/gh-readonly-queue/main/pr-{pr}-{base}",
        "object": {"sha": sha},
    }


class Harness:
    """Runs report_queue_gates.sh beside fake agent_gate.sh and report_queue_gate.sh
    scripts that log their arguments, with a fake gh serving the queue refs."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.folder = path / "scripts"
        self.folder.mkdir()
        for name in ("report_queue_gates.sh", "gh_api.sh"):
            shutil.copy(SCRIPTS / name, self.folder / name)
        self.log = path / "calls"
        self.log.touch()
        self.gate("run")
        self.fake("report_queue_gate.sh", "")
        self.env = {
            **os.environ,
            "PATH": f"{self.gh.bin_dir}:{os.environ['PATH']}",
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
        }

    def fake(self, name: str, out: str) -> None:
        script = self.folder / name
        script.write_text(f'#!/bin/sh\necho "{name} $*" >> "{self.log}"\n{out}\n')
        script.chmod(0o755)

    def gate(self, verdict: str) -> None:
        """Sets what agent_gate.sh prints."""
        self.fake("agent_gate.sh", f'echo "{verdict}"')

    def refs(self, *refs: dict[str, object]) -> None:
        self.gh.serve("api */git/matching-refs/*", list(refs))

    def run(self, pr: str = "42") -> tuple[subprocess.CompletedProcess[str], list[str]]:
        done = subprocess.run(
            [str(self.folder / "report_queue_gates.sh"), pr],
            env=self.env,
            capture_output=True,
            text=True,
        )
        return done, self.log.read_text().splitlines()


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestReportQueueGates:
    def test_should_report_each_group_of_an_agent_pull_request(
        self, harness: Harness
    ) -> None:
        harness.refs(ref(42), ref(7), ref(42, base=OTHER, sha=BASE))
        done, calls = harness.run()
        assert done.returncode == 0, done.stderr
        assert calls == [
            "agent_gate.sh 42 shepherd -",
            f"report_queue_gate.sh gh-readonly-queue/main/pr-42-{BASE} {OTHER}",
            f"report_queue_gate.sh gh-readonly-queue/main/pr-42-{OTHER} {BASE}",
        ]

    def test_should_not_take_a_group_of_a_longer_number(self, harness: Harness) -> None:
        harness.refs(ref(142), ref(421))
        done, calls = harness.run()
        assert done.returncode == 0, done.stderr
        assert calls == []

    def test_should_ask_no_gate_without_a_group(self, harness: Harness) -> None:
        harness.refs()
        done, calls = harness.run()
        assert done.returncode == 0, done.stderr
        assert calls == []

    def test_should_leave_the_group_of_another_pull_request(
        self, harness: Harness
    ) -> None:
        harness.refs(ref(42))
        harness.gate("skip an agent did not open the pull request")
        done, calls = harness.run()
        assert done.returncode == 0, done.stderr
        assert calls == ["agent_gate.sh 42 shepherd -"]

    def test_should_fail_loud_when_the_gate_fails(self, harness: Harness) -> None:
        harness.refs(ref(42))
        harness.fake("agent_gate.sh", "exit 1")
        done, calls = harness.run()
        assert done.returncode != 0
        assert calls == ["agent_gate.sh 42 shepherd -"]

    def test_should_fail_loud_when_a_report_fails(self, harness: Harness) -> None:
        harness.refs(ref(42))
        harness.fake("report_queue_gate.sh", "exit 1")
        done, _ = harness.run()
        assert done.returncode != 0

    def test_should_refuse_a_number_that_is_not_one(self, harness: Harness) -> None:
        done, calls = harness.run("4.")
        assert done.returncode != 0
        assert calls == []
