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

SCRIPT = Path(__file__).resolve().parents[1] / "apt_install.sh"

# Prints the status abbreviation stored in $STATUS_DIR/<package>, or fails as dpkg-query
# does for a package it does not know.
DPKG_QUERY = """#!/usr/bin/env bash
file="$STATUS_DIR/${@: -1}"
[[ -f $file ]] || exit 1
cat "$file"
"""

SUDO = """#!/usr/bin/env bash
echo "$*" >> "$SUDO_LOG"
"""


class Harness:
    """Stub dpkg-query and sudo executables first on PATH."""

    def __init__(self, path: Path) -> None:
        bin_dir = path / "bin"
        bin_dir.mkdir()
        for name, body in {"dpkg-query": DPKG_QUERY, "sudo": SUDO}.items():
            (bin_dir / name).write_text(body)
            (bin_dir / name).chmod(0o755)
        self.status_dir = path / "status"
        self.status_dir.mkdir()
        self.sudo_log = path / "sudo.log"
        self.env = {
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "STATUS_DIR": str(self.status_dir),
            "SUDO_LOG": str(self.sudo_log),
        }

    def status(self, package: str, abbrev: str) -> None:
        (self.status_dir / package).write_text(abbrev)

    def run(self, *packages: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), *packages], env=self.env, capture_output=True, text=True
        )

    def sudo_calls(self) -> list[str]:
        if not self.sudo_log.exists():
            return []
        return self.sudo_log.read_text().splitlines()


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestAptInstall:
    def test_skips_apt_when_every_package_is_installed(self, harness: Harness) -> None:
        harness.status("libtool", "ii ")
        harness.status("autoconf", "ii ")
        result = harness.run("libtool", "autoconf")
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == []

    def test_installs_only_the_missing_packages(self, harness: Harness) -> None:
        harness.status("libtool", "ii ")
        harness.status("autoconf", "rc ")
        harness.status("automake", "iU ")
        result = harness.run("libtool", "autoconf", "automake", "libsystemd-dev")
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == [
            "apt-get update",
            "apt-get install -y autoconf automake libsystemd-dev",
        ]
