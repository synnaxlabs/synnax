#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import shutil
import subprocess
from pathlib import Path

import pytest
from scripts_common import read_lines, stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "nilinuxrt_install_script.sh"
BINARY = "synnax-driver-v0.63.0-nilinuxrt"
URL = (
    "https://github.com/synnaxlabs/synnax/releases/download/driver/v0.63.0/"
    "synnax-driver-v0.63.0-nilinuxrt"
)

# Logs each command, and fails the one that $FAIL names.
DRIVER = """#!/usr/bin/env bash
echo "$1" >> "$LOG"
[ "$1" != "$FAIL" ]
"""
# Saves $SERVED under the name in the URL, or fails as curl -f does on a 404.
CURL = """#!/usr/bin/env bash
echo "curl $*" >> "$LOG"
[ -f "$SERVED" ] || exit 22
cp "$SERVED" "$(basename "${@: -1}")"
"""
SUDO = """#!/usr/bin/env bash
echo sudo >> "$LOG"
exec "$@"
"""


class Target:
    """A computer that runs the install script of a released Driver."""

    def __init__(self, path: Path) -> None:
        self.released = path / "build" / BINARY
        self.released.parent.mkdir()
        self.released.write_text(DRIVER)
        self.log = path / "log"
        self.home = path / "home"
        self.home.mkdir()
        self.bin_dir = write_stubs(path / "bin", {"curl": CURL, "sudo": SUDO})
        self.env = stub_env(
            self.bin_dir,
            LOG=str(self.log),
            SERVED=str(self.released),
            FAIL="",
            GITHUB_REPOSITORY="synnaxlabs/synnax",
            RELEASE_TAG="driver/v0.63.0",
        )
        self.script = subprocess.run(
            [str(SCRIPT), str(self.released)],
            env=self.env,
            capture_output=True,
            text=True,
            check=True,
        ).stdout

    def install(self) -> tuple[subprocess.CompletedProcess[str], list[str]]:
        """Runs the install script, and returns the result and the logged commands."""
        bash = shutil.which("bash")
        assert bash is not None
        result = subprocess.run(
            [bash, "-c", self.script],
            cwd=self.home,
            env=self.env,
            capture_output=True,
            text=True,
        )
        return result, read_lines(self.log)


@pytest.fixture
def target(tmp_path: Path) -> Target:
    return Target(tmp_path)


class TestNILinuxRTInstallScript:
    """Tests for the script that installs the Driver on NI Linux Real-Time."""

    def test_should_install_the_released_driver(self, target: Target) -> None:
        result, commands = target.install()
        assert result.returncode == 0, result.stderr
        assert commands == [f"curl -fLO {URL}", "stop", "sudo", "install", "start"]

    def test_should_install_when_no_driver_can_stop(self, target: Target) -> None:
        target.env["FAIL"] = "stop"
        result, commands = target.install()
        assert result.returncode == 0, result.stderr
        assert commands[1:] == ["stop", "sudo", "install", "start"]

    def test_should_run_nothing_of_a_download_with_another_hash(
        self, target: Target, tmp_path: Path
    ) -> None:
        other = tmp_path / "other"
        other.write_text(DRIVER + "# changed\n")
        target.env["SERVED"] = str(other)
        result, commands = target.install()
        assert result.returncode == 1
        assert "Nothing was installed" in result.stderr
        assert commands == [f"curl -fLO {URL}"]
        assert not (target.home / BINARY).exists()

    def test_should_run_nothing_after_a_failed_download(self, target: Target) -> None:
        # The Driver of an earlier run is still there.
        shutil.copy(target.released, target.home / BINARY)
        target.env["SERVED"] = "missing"
        result, commands = target.install()
        assert result.returncode == 22
        assert commands == [f"curl -fLO {URL}"]

    def test_should_not_start_after_a_failed_install(self, target: Target) -> None:
        target.env["FAIL"] = "install"
        result, commands = target.install()
        assert result.returncode != 0
        assert commands[-1] == "install"

    def test_should_name_the_package_when_sha256sum_is_missing(
        self, target: Target
    ) -> None:
        target.env["PATH"] = str(target.bin_dir)
        result, commands = target.install()
        assert result.returncode == 1
        assert "opkg install coreutils" in result.stderr
        assert commands == []
