#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path

import pytest
from scripts_common import stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "apt_lock_retry.sh"
LISTS_LOCK = (
    "E: Could not get lock /var/lib/apt/lists/lock. It is held by process 312221 "
    "(apt-get)"
)
ARCHIVES_LOCK = (
    "E: Could not get lock /var/cache/apt/archives/lock. It is held by process 1 "
    "(apt-get)"
)
DPKG_LOCK = "E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 1"

# Logs each call, then prints the next line of $OUTPUTS to stderr and exits with the
# next status of $STATUSES. After the last line, prints nothing and exits 0.
APT = """#!/usr/bin/env bash
echo "$*" >> "$CALLS"
n=$(wc -l < "$CALLS")
line=$(sed -n "${n}p" "$OUTPUTS")
[[ -n $line ]] && echo "$line" >&2
exit "$(sed -n "${n}p" "$STATUSES" | grep . || echo 0)"
"""

# Logs the wait instead of waiting.
SLEEP = """#!/usr/bin/env bash
echo "$*" >> "$SLEEPS"
"""


class Harness:
    """A stub apt command and a stub sleep first on PATH."""

    def __init__(self, path: Path) -> None:
        bin_dir = write_stubs(path / "bin", {"apt": APT, "sleep": SLEEP})
        self.calls = path / "calls"
        self.sleeps = path / "sleeps"
        self.outputs = path / "outputs"
        self.statuses = path / "statuses"
        self.env = stub_env(
            bin_dir,
            CALLS=str(self.calls),
            SLEEPS=str(self.sleeps),
            OUTPUTS=str(self.outputs),
            STATUSES=str(self.statuses),
        )

    def run(self, results: list[tuple[str, int]]) -> subprocess.CompletedProcess[str]:
        self.outputs.write_text("".join(f"{out}\n" for out, _ in results))
        self.statuses.write_text("".join(f"{code}\n" for _, code in results))
        return subprocess.run(
            [str(SCRIPT), "apt", "update", "-qq"],
            env=self.env,
            capture_output=True,
            text=True,
            timeout=30,
        )

    def call_count(self) -> int:
        return len(self.calls.read_text().splitlines())

    def sleep_count(self) -> int:
        if not self.sleeps.exists():
            return 0
        return len(self.sleeps.read_text().splitlines())


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestAptLockRetry:
    def test_runs_the_command_once_when_it_passes(self, harness: Harness) -> None:
        result = harness.run([("Reading package lists...", 0)])
        assert result.returncode == 0, result.stderr
        assert harness.calls.read_text() == "update -qq\n"
        assert "Reading package lists..." in result.stdout
        assert harness.sleep_count() == 0

    @pytest.mark.parametrize("lock", [LISTS_LOCK, ARCHIVES_LOCK])
    def test_runs_the_command_again_while_a_lock_is_held(
        self, harness: Harness, lock: str
    ) -> None:
        result = harness.run([(lock, 100), (lock, 100), ("", 0)])
        assert result.returncode == 0, result.stderr
        assert harness.call_count() == 3
        assert harness.sleeps.read_text() == "10\n10\n"

    def test_keeps_the_status_of_another_failure(self, harness: Harness) -> None:
        result = harness.run([("E: Unable to locate package nope", 100)])
        assert result.returncode == 100
        assert harness.call_count() == 1
        assert harness.sleep_count() == 0

    def test_does_not_retry_the_dpkg_lock(self, harness: Harness) -> None:
        result = harness.run([(DPKG_LOCK, 100)])
        assert result.returncode == 100
        assert harness.call_count() == 1

    def test_fails_when_the_lock_stays_held_for_60_tries(
        self, harness: Harness
    ) -> None:
        result = harness.run([(LISTS_LOCK, 100)] * 60)
        assert result.returncode == 100
        assert harness.call_count() == 60
        assert harness.sleep_count() == 59
        assert "stayed held for 10 minutes" in result.stdout
