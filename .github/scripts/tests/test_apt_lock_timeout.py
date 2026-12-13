#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import subprocess
from pathlib import Path

import pytest

SCRIPT = Path(__file__).resolve().parents[1] / "apt_lock_timeout.sh"
SETTING = 'DPkg::Lock::Timeout "600";\n'

# Logs the command, then runs it.
SUDO = """#!/usr/bin/env bash
echo "$*" >> "$SUDO_LOG"
exec "$@"
"""


class Harness:
    """A stub sudo first on PATH, and an apt config file in a temporary directory."""

    def __init__(self, path: Path) -> None:
        bin_dir = path / "bin"
        bin_dir.mkdir()
        (bin_dir / "sudo").write_text(SUDO)
        (bin_dir / "sudo").chmod(0o755)
        self.conf = path / "90-lock-timeout"
        self.sudo_log = path / "sudo.log"
        self.env = {
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "SUDO_LOG": str(self.sudo_log),
            "APT_CONF_FILE": str(self.conf),
        }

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
