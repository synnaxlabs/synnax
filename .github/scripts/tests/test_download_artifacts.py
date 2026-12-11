#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import platform
import subprocess
from pathlib import Path

import pytest

SCRIPT = (
    Path(__file__).resolve().parents[3] / "integration/scripts/download_artifacts.sh"
)
OS = "macos" if platform.system() == "Darwin" else "linux"
RUN = "7"
ATTEMPT = "1"

# Stands in for download_run_artifacts.sh: logs the call and makes the folder of one
# artifact with its binary in it, as a download with a pattern does.
DOWNLOAD = """#!/usr/bin/env bash
echo "$*" >> "$LOG"
case "$2" in
    synnax-core*) mkdir -p "$3/synnax-core-$OS"; touch "$3/synnax-core-$OS/synnax-v1" ;;
    synnax-driver-release-*) mkdir -p "$3/$2"; touch "$3/$2/$2" ;;
    synnax-driver-*) mkdir -p "$3/$2"; touch "$3/$2/synnax-driver-v1" ;;
esac
"""


class Runner:
    """Runs the script in a scratch checkout with its own HOME."""

    def __init__(self, tmp_path: Path) -> None:
        self.root = tmp_path / "checkout"
        self.home = tmp_path / "home"
        self.output = tmp_path / "output"
        self.log = tmp_path / "log"
        scripts = self.root / ".github/scripts"
        scripts.mkdir(parents=True)
        self.home.mkdir()
        self.output.touch()
        self.log.touch()
        download = scripts / "download_run_artifacts.sh"
        download.write_text(DOWNLOAD)
        download.chmod(0o755)
        bin_dir = tmp_path / "bin"
        bin_dir.mkdir()
        gh = bin_dir / "gh"
        gh.write_text("#!/usr/bin/env bash\n")
        gh.chmod(0o755)
        self.env = {
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "HOME": str(self.home),
            "GITHUB_OUTPUT": str(self.output),
            "GITHUB_RUN_ATTEMPT": ATTEMPT,
            "LOG": str(self.log),
            "OS": OS,
            "REF_RUN_ID": RUN,
            "VERSION_SKEW": "true",
        }

    def run(self, artifacts: str = "") -> subprocess.CompletedProcess[str]:
        env = {**self.env, "ARTIFACTS": artifacts}
        return subprocess.run(
            ["bash", str(SCRIPT)],
            cwd=self.root,
            env=env,
            capture_output=True,
            text=True,
        )

    def install(self, key: str = f"{RUN}-{ATTEMPT}") -> None:
        """Puts the binaries of a run attempt on the runner."""
        binaries = self.home / "synnax-binaries"
        binaries.mkdir()
        for name in ("synnax", "synnax-driver", "synnax-driver-release"):
            (binaries / name).touch()
        (binaries / ".run-id").write_text(f"{key}\n")

    def downloaded(self) -> None:
        """Puts the artifacts in the folders the workflow downloads them to."""
        core = self.root / "binaries" / f"synnax-core-{OS}"
        core.mkdir(parents=True)
        (core / "synnax-v1").touch()
        driver = self.root / "driver-binaries" / f"synnax-driver-{OS}"
        driver.mkdir(parents=True)
        (driver / "synnax-driver-v1").touch()
        release = f"synnax-driver-release-{OS}"
        (self.root / "release-binaries" / release).mkdir(parents=True)
        (self.root / "release-binaries" / release / release).touch()

    def downloads(self) -> list[str]:
        return self.log.read_text().splitlines()

    def installed(self) -> list[str]:
        return sorted(p.name for p in (self.home / "synnax-binaries").iterdir())


@pytest.fixture
def runner(tmp_path: Path) -> Runner:
    return Runner(tmp_path)


INSTALLED = [".run-id", "synnax", "synnax-driver", "synnax-driver-release"]


class TestCheck:
    """Tests for ARTIFACTS=check."""

    def test_reports_missing_binaries(self, runner: Runner) -> None:
        assert runner.run("check").returncode == 0
        assert runner.output.read_text() == "present=false\n"

    def test_reports_the_binaries_of_this_attempt(self, runner: Runner) -> None:
        runner.install()
        assert runner.run("check").returncode == 0
        assert runner.output.read_text() == "present=true\n"

    def test_ignores_the_binaries_of_another_attempt(self, runner: Runner) -> None:
        runner.install(f"{RUN}-2")
        assert runner.run("check").returncode == 0
        assert runner.output.read_text() == "present=false\n"

    def test_downloads_nothing(self, runner: Runner) -> None:
        runner.run("check")
        assert runner.downloads() == []


class TestLocal:
    """Tests for ARTIFACTS=local."""

    def test_installs_the_downloaded_artifacts(self, runner: Runner) -> None:
        runner.downloaded()
        result = runner.run("local")
        assert result.returncode == 0, result.stdout + result.stderr
        assert runner.downloads() == []
        assert runner.installed() == INSTALLED
        run_id = (runner.home / "synnax-binaries/.run-id").read_text()
        assert run_id == f"{RUN}-{ATTEMPT}\n"

    def test_fails_without_the_core(self, runner: Runner) -> None:
        assert runner.run("local").returncode != 0


class TestDownload:
    """Tests for the script with no ARTIFACTS value."""

    def test_downloads_and_installs_each_artifact(self, runner: Runner) -> None:
        result = runner.run()
        assert result.returncode == 0, result.stdout + result.stderr
        assert runner.downloads() == [
            f"{RUN} synnax-core*{OS} ./binaries",
            f"{RUN} synnax-driver-{OS} ./driver-binaries",
            f"{RUN} synnax-driver-release-{OS} ./release-binaries",
        ]
        assert runner.installed() == INSTALLED

    def test_skips_the_binaries_of_this_attempt(self, runner: Runner) -> None:
        runner.install()
        assert runner.run().returncode == 0
        assert runner.downloads() == []
