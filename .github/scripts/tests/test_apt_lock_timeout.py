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

SCRIPT = Path(__file__).resolve().parents[1] / "apt_lock_timeout.sh"
SETTING = 'DPkg::Lock::Timeout "600";\n'

# Logs the command, then runs it.
SUDO = """#!/usr/bin/env bash
echo "$*" >> "$SUDO_LOG"
exec "$@"
"""

# Fails as apt-get check does while dpkg has unfinished work.
APT_GET = """#!/usr/bin/env bash
if [[ -f $APT_ERROR ]]; then
    cat "$APT_ERROR" >&2
    exit 100
fi
if [[ -n $(ls "$DPKG_UPDATES_DIR") && ! -f $DPKG_AT_WORK ]]; then
    echo "E: dpkg was interrupted, you must manually run" \\
        "'sudo dpkg --configure -a' to correct the problem. " >&2
    exit 100
fi
"""

# Finishes the work, or fails on the lock for as many calls as DPKG_LOCKED holds.
DPKG = """#!/usr/bin/env bash
left=$(cat "$DPKG_LOCKED" 2> /dev/null || echo 0)
if ((left > 0)); then
    echo $((left - 1)) > "$DPKG_LOCKED"
    echo "dpkg: error: dpkg frontend lock was locked by another process" >&2
    exit 2
fi
rm -f "$DPKG_UPDATES_DIR"/*
"""

CHECK = "apt-get check -qq"
REPAIR = (
    "env DEBIAN_FRONTEND=noninteractive dpkg --force-confdef --force-confold "
    "--configure -a"
)


class Harness:
    """Stubs of sudo, apt-get, and dpkg first on PATH, and the files that the script
    uses in a temporary directory."""

    def __init__(self, path: Path) -> None:
        bin_dir = write_stubs(
            path / "bin", {"sudo": SUDO, "apt-get": APT_GET, "dpkg": DPKG}
        )
        self.updates = path / "updates"
        self.updates.mkdir()
        self.at_work = path / "at_work"
        self.apt_error = path / "apt_error"
        self.locked = path / "locked"
        self.conf = path / "90-lock-timeout"
        self.sudo_log = path / "sudo.log"
        self.env = stub_env(
            bin_dir,
            SUDO_LOG=str(self.sudo_log),
            APT_CONF_FILE=str(self.conf),
            DPKG_UPDATES_DIR=str(self.updates),
            DPKG_AT_WORK=str(self.at_work),
            DPKG_LOCKED=str(self.locked),
            APT_ERROR=str(self.apt_error),
        )

    def run(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT)], env=self.env, capture_output=True, text=True, timeout=30
        )

    def sudo_calls(self) -> list[str]:
        if not self.sudo_log.exists():
            return []
        return self.sudo_log.read_text().splitlines()


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestAptLockTimeout:
    def test_writes_the_setting_when_the_file_is_missing(
        self, harness: Harness
    ) -> None:
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.conf.read_text() == SETTING
        assert harness.sudo_calls() == [f"tee {harness.conf}"]

    def test_replaces_a_wrong_setting(self, harness: Harness) -> None:
        harness.conf.write_text('DPkg::Lock::Timeout "60";\n')
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.conf.read_text() == SETTING

    def test_skips_the_write_when_the_setting_matches(self, harness: Harness) -> None:
        harness.conf.write_text(SETTING)
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == []


class TestInterruptedDpkg:
    @pytest.fixture(autouse=True)
    def _unfinished_work(self, harness: Harness) -> None:
        harness.conf.write_text(SETTING)
        (harness.updates / "0000").touch()

    def test_finishes_the_work(self, harness: Harness) -> None:
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == [CHECK, REPAIR]
        assert list(harness.updates.iterdir()) == []

    def test_sets_the_lock_timeout_before_the_check(self, harness: Harness) -> None:
        harness.conf.unlink()
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == [f"tee {harness.conf}", CHECK, REPAIR]

    def test_leaves_a_dpkg_at_work_alone(self, harness: Harness) -> None:
        harness.at_work.touch()
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == [CHECK]

    def test_tries_again_when_another_process_takes_the_lock(
        self, harness: Harness
    ) -> None:
        harness.locked.write_text("1")
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == [CHECK, REPAIR] * 2
        assert list(harness.updates.iterdir()) == []

    def test_stops_after_five_attempts(self, harness: Harness) -> None:
        harness.locked.write_text("99")
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == [CHECK, REPAIR] * 5

    def test_leaves_any_other_error_to_the_next_apt_get(self, harness: Harness) -> None:
        harness.apt_error.write_text("E: Unmet dependencies.\n")
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == [CHECK]
