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

SCRIPT = Path(__file__).resolve().parents[1] / "apt_install.sh"

# Prints the status abbreviation stored in $STATUS_DIR/<package>, or fails as dpkg-query
# does for a package it does not know.
DPKG_QUERY = """#!/usr/bin/env bash
file="$STATUS_DIR/${@: -1}"
[[ -f $file ]] || exit 1
cat "$file"
"""

# Logs the command, then stalls when it starts with $STALL, or exits with $FAIL when it
# starts with $FAIL_CALL. It runs tee, which writes the apt config.
SUDO = """#!/usr/bin/env bash
echo "$*" >> "$SUDO_LOG"
if [[ $1 == tee ]]; then exec "$@"; fi
if [[ -n ${STALL:-} && $* == "$STALL"* ]]; then exec sleep 60; fi
if [[ -n ${FAIL_CALL:-} && $* == "$FAIL_CALL"* ]]; then exit "$FAIL"; fi
"""

# Runs the command under the real timeout with a limit of 1 second.
TIMEOUT = """#!/usr/bin/env bash
shift
exec "$REAL_TIMEOUT" 1 "$@"
"""


class Harness:
    """Stub dpkg-query, sudo, and timeout executables first on PATH."""

    def __init__(self, path: Path) -> None:
        real_timeout = shutil.which("timeout")
        if real_timeout is None:
            pytest.skip("needs coreutils timeout")
        bin_dir = path / "bin"
        bin_dir.mkdir()
        stubs = {"dpkg-query": DPKG_QUERY, "sudo": SUDO, "timeout": TIMEOUT}
        for name, body in stubs.items():
            (bin_dir / name).write_text(body)
            (bin_dir / name).chmod(0o755)
        self.status_dir = path / "status"
        self.status_dir.mkdir()
        self.sudo_log = path / "sudo.log"
        self.apt_conf = path / "90-lock-timeout"
        self.apt_sources = path / "sources.list.d"
        self.apt_sources.mkdir()
        self.env = {
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "STATUS_DIR": str(self.status_dir),
            "SUDO_LOG": str(self.sudo_log),
            "APT_CONF_FILE": str(self.apt_conf),
            "APT_SOURCES_DIR": str(self.apt_sources),
            "REAL_TIMEOUT": real_timeout,
        }

    def status(self, package: str, abbrev: str) -> None:
        (self.status_dir / package).write_text(abbrev)

    def stall(self, call: str) -> None:
        self.env["STALL"] = call

    def fail(self, call: str, status: int) -> None:
        self.env["FAIL_CALL"] = call
        self.env["FAIL"] = str(status)

    def run(self, *packages: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), *packages],
            env=self.env,
            capture_output=True,
            text=True,
            timeout=30,
        )

    def sudo_calls(self) -> list[str]:
        """The apt-get calls."""
        if not self.sudo_log.exists():
            return []
        lines = self.sudo_log.read_text().splitlines()
        return [line for line in lines if not line.startswith("tee ")]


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
        assert not harness.apt_conf.exists()

    def test_installs_only_the_missing_packages(self, harness: Harness) -> None:
        harness.status("libtool", "ii ")
        harness.status("autoconf", "rc ")
        harness.status("automake", "iU ")
        result = harness.run("libtool", "autoconf", "automake", "libsystemd-dev")
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == [
            "apt-get check -qq",
            "apt-get update",
            "apt-get install -y --download-only autoconf automake libsystemd-dev",
            "apt-get install -y autoconf automake libsystemd-dev",
        ]

    def test_sets_the_lock_timeout_before_apt_runs(self, harness: Harness) -> None:
        result = harness.run("autoconf")
        assert result.returncode == 0, result.stderr
        assert harness.apt_conf.read_text() == 'DPkg::Lock::Timeout "600";\n'

    def test_drops_the_microsoft_source_before_apt_runs(self, harness: Harness) -> None:
        source = harness.apt_sources / "microsoft-prod.list"
        source.write_text(
            "deb https://packages.microsoft.com/ubuntu/26.04/prod x main\n"
        )
        result = harness.run("autoconf")
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls()[:2] == [f"rm -f {source}", "apt-get check -qq"]

    def test_reports_a_held_lock_as_no_slow_mirror(self, harness: Harness) -> None:
        harness.fail("apt-get check", 100)
        result = harness.run("autoconf")
        assert result.returncode == 100
        assert "::error::" not in result.stdout
        assert harness.sudo_calls() == ["apt-get check -qq"]

    @pytest.mark.parametrize(
        ("call", "download"),
        [
            ("apt-get update", "the package lists"),
            ("apt-get install -y --download-only", "the packages"),
        ],
    )
    def test_fails_fast_when_a_mirror_stalls(
        self, harness: Harness, call: str, download: str
    ) -> None:
        harness.stall(call)
        result = harness.run("autoconf")
        assert result.returncode == 124
        assert (
            f"::error::The download of {download} did not finish in 5 minutes. A "
            "package mirror is too slow; run the job again."
        ) in result.stdout
        assert "apt-get install -y autoconf" not in harness.sudo_calls()

    def test_reports_no_slow_mirror_when_apt_fails(self, harness: Harness) -> None:
        harness.fail("apt-get install -y --download-only", 100)
        result = harness.run("autoconf")
        assert result.returncode == 100
        assert "::error::" not in result.stdout
        assert "apt-get install -y autoconf" not in harness.sudo_calls()
