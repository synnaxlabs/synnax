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

SCRIPT = Path(__file__).resolve().parents[1] / "apt_drop_microsoft.sh"

# Logs the command, then runs it.
SUDO = """#!/usr/bin/env bash
echo "$*" >> "$SUDO_LOG"
exec "$@"
"""

MICROSOFT_LIST = (
    "deb [arch=amd64,arm64,armhf] https://packages.microsoft.com/ubuntu/26.04/prod "
    "resolute main\n"
)
MICROSOFT_SOURCES = (
    "Types: deb\nURIs: https://packages.microsoft.com/repos/azure-cli/\n"
    "Suites: resolute\nComponents: main\n"
)
UBUNTU_SOURCES = (
    "Types: deb\nURIs: http://azure.archive.ubuntu.com/ubuntu/\n"
    "Suites: resolute\nComponents: main\n"
)


class Harness:
    """A stub sudo first on PATH, and an apt sources directory in a temporary
    directory."""

    def __init__(self, path: Path) -> None:
        bin_dir = path / "bin"
        bin_dir.mkdir()
        (bin_dir / "sudo").write_text(SUDO)
        (bin_dir / "sudo").chmod(0o755)
        self.sources = path / "sources.list.d"
        self.sources.mkdir()
        self.sudo_log = path / "sudo.log"
        self.env = {
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "SUDO_LOG": str(self.sudo_log),
            "APT_SOURCES_DIR": str(self.sources),
        }

    def write(self, name: str, content: str) -> None:
        (self.sources / name).write_text(content)

    def files(self) -> list[str]:
        return sorted(p.name for p in self.sources.iterdir())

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


class TestAptDropMicrosoft:
    def test_removes_the_microsoft_sources_in_both_formats(
        self, harness: Harness
    ) -> None:
        harness.write("microsoft-prod.list", MICROSOFT_LIST)
        harness.write("azure-cli.sources", MICROSOFT_SOURCES)
        harness.write("ubuntu.sources", UBUNTU_SOURCES)
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.files() == ["ubuntu.sources"]

    def test_keeps_files_that_apt_does_not_read(self, harness: Harness) -> None:
        harness.write("microsoft-prod.list.save", MICROSOFT_LIST)
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.files() == ["microsoft-prod.list.save"]
        assert harness.sudo_calls() == []

    def test_does_nothing_when_no_source_names_microsoft(
        self, harness: Harness
    ) -> None:
        harness.write("ubuntu.sources", UBUNTU_SOURCES)
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.files() == ["ubuntu.sources"]
        assert harness.sudo_calls() == []

    def test_succeeds_when_the_directory_is_missing(self, harness: Harness) -> None:
        harness.env["APT_SOURCES_DIR"] = str(harness.sources / "missing")
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == []
