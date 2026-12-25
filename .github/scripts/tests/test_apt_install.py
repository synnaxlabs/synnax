#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
import shutil
import subprocess
from pathlib import Path

import pytest
from scripts_common import stub_env, write_stubs

REPO = Path(__file__).resolve().parents[3]
SCRIPT = REPO / ".github" / "scripts" / "apt_install.sh"
BOUND = "timeout -k 10 120"
# The one file that still lets Playwright run apt with no time limit.
UNBOUNDED = REPO / ".github" / "actions" / "setup-browsers" / "action.yaml"

# Prints the status abbreviation stored in $STATUS_DIR/<package>, or fails as dpkg-query
# does for a package it does not know.
DPKG_QUERY = """#!/usr/bin/env bash
file="$STATUS_DIR/${@: -1}"
[[ -f $file ]] || exit 1
cat "$file"
"""

# Logs the command, then runs it.
SUDO = """#!/usr/bin/env bash
echo "$*" >> "$SUDO_LOG"
exec "$@"
"""

# Hangs for the first $STALLS calls that start with $STALL, or exits with $FAIL when the
# call starts with $FAIL_CALL. An update brings the package lists, and an install that
# is no download brings the packages that Playwright misses.
APT_GET = """#!/usr/bin/env bash
if [[ -n ${STALL:-} && $* == "$STALL"* ]]; then
    echo stall >> "$STALL_LOG"
    if (($(wc -l < "$STALL_LOG") <= STALLS)); then exec sleep 3600; fi
fi
if [[ -n ${FAIL_CALL:-} && $* == "$FAIL_CALL"* ]]; then exit "$FAIL"; fi
if [[ $1 == update ]]; then touch "$LISTS"; fi
if [[ $1 == install && $* != *--download-only* ]]; then rm -f "$MISSING"; fi
"""

# Runs the command under the real timeout with a limit of 1 second.
TIMEOUT = """#!/usr/bin/env bash
shift 3
exec "$REAL_TIMEOUT" -k 1 1 "$@"
"""

# Reports the packages in $MISSING as playwright install --with-deps --dry-run does.
PLAYWRIGHT = """#!/usr/bin/env bash
echo "$*" >> "$PLAYWRIGHT_LOG"
if [[ ! -f $LISTS ]]; then
    echo "Failed to install browsers"
    echo "Error: 'apt-get install -s' exited with code 100:"
    echo "E: Unable to locate package libnss3"
    exit 1
fi
if [[ -f $MISSING ]]; then
    echo "Missing system dependencies ($(wc -l < "$MISSING")):"
    sed 's/^/  /' "$MISSING"
    status=1
else
    echo "All system dependencies are installed."
fi
echo "Chrome for Testing 159.0.8154.6 (playwright chromium v1255)"
echo "  Install location:    /home/runner/.cache/ms-playwright/chromium-1255"
echo "[ELIFECYCLE] Command failed with exit code 1."
exit "${status:-0}"
"""


class Harness:
    """Stubs of the commands that the script runs first on PATH."""

    def __init__(self, path: Path) -> None:
        real_timeout = shutil.which("timeout")
        if real_timeout is None:
            pytest.skip("needs coreutils timeout")
        stubs = {
            "apt-get": APT_GET,
            "dpkg-query": DPKG_QUERY,
            "playwright": PLAYWRIGHT,
            "sudo": SUDO,
            "timeout": TIMEOUT,
        }
        bin_dir = write_stubs(path / "bin", stubs)
        self.status_dir = path / "status"
        self.status_dir.mkdir()
        self.sudo_log = path / "sudo.log"
        self.apt_conf = path / "90-lock-timeout"
        self.apt_sources = path / "sources.list.d"
        self.apt_sources.mkdir()
        self.mirrors = path / "apt-mirrors.txt"
        self.lists = path / "lists"
        self.missing = path / "missing"
        self.playwright_log = path / "playwright.log"
        self.env = stub_env(
            bin_dir,
            STATUS_DIR=str(self.status_dir),
            SUDO_LOG=str(self.sudo_log),
            APT_CONF_FILE=str(self.apt_conf),
            DPKG_UPDATES_DIR=str(path / "updates"),
            APT_SOURCES_DIR=str(self.apt_sources),
            APT_MIRRORS_FILE=str(self.mirrors),
            REAL_TIMEOUT=real_timeout,
            STALL_LOG=str(path / "stall.log"),
            LISTS=str(self.lists),
            MISSING=str(self.missing),
            PLAYWRIGHT_LOG=str(self.playwright_log),
        )

    def status(self, package: str, abbrev: str) -> None:
        (self.status_dir / package).write_text(abbrev)

    def stall(self, call: str, times: int) -> None:
        self.env["STALL"] = call
        self.env["STALLS"] = str(times)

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
        """The calls of sudo, without the write of the apt config."""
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
            f"{BOUND} apt-get update",
            f"{BOUND} apt-get install -y --download-only autoconf automake "
            "libsystemd-dev",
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
        harness.fail("check", 100)
        result = harness.run("autoconf")
        assert result.returncode == 100
        assert "::error::" not in result.stdout
        assert harness.sudo_calls() == ["apt-get check -qq"]

    @pytest.mark.parametrize("call", ["update", "install -y --download-only"])
    def test_tries_again_when_a_mirror_stalls(
        self, harness: Harness, call: str
    ) -> None:
        harness.stall(call, times=1)
        result = harness.run("autoconf")
        assert result.returncode == 0, result.stderr
        assert "(try 1 of 3)" in result.stdout
        assert "::error::" not in result.stdout
        calls = harness.sudo_calls()
        assert len([c for c in calls if c.startswith(f"{BOUND} apt-get {call}")]) == 2
        assert calls[-1] == "apt-get install -y autoconf"

    @pytest.mark.parametrize(
        ("stalls", "azure", "archive"), [(0, 1, 2), (1, 2, 1), (2, 1, 2)]
    )
    def test_swaps_the_first_two_mirrors_after_each_stall(
        self, harness: Harness, stalls: int, azure: int, archive: int
    ) -> None:
        mirrors = (
            "http://azure.archive.ubuntu.com/ubuntu/\tpriority:{}\n"
            "https://archive.ubuntu.com/ubuntu/\tpriority:{}\n"
            "https://security.ubuntu.com/ubuntu/\tpriority:3\n"
        )
        harness.mirrors.write_text(mirrors.format(1, 2))
        harness.stall("update", times=stalls)
        result = harness.run("autoconf")
        assert result.returncode == 0, result.stderr
        assert harness.mirrors.read_text() == mirrors.format(azure, archive)

    def test_keeps_a_list_with_one_mirror(self, harness: Harness) -> None:
        mirror = "https://archive.ubuntu.com/ubuntu/\tpriority:1\n"
        harness.mirrors.write_text(mirror)
        harness.stall("update", times=1)
        result = harness.run("autoconf")
        assert result.returncode == 0, result.stderr
        assert harness.mirrors.read_text() == mirror

    @pytest.mark.parametrize(
        ("call", "download"),
        [
            ("update", "the package lists"),
            ("install -y --download-only", "the packages"),
        ],
    )
    def test_fails_when_a_mirror_stalls_three_times(
        self, harness: Harness, call: str, download: str
    ) -> None:
        harness.stall(call, times=3)
        result = harness.run("autoconf")
        assert result.returncode == 124
        assert (
            f"::error::The download of {download} did not finish in 3 attempts of 2 "
            "minutes. A package mirror is too slow; run the job again."
        ) in result.stdout
        assert "apt-get install -y autoconf" not in harness.sudo_calls()

    def test_reports_no_slow_mirror_when_apt_fails(self, harness: Harness) -> None:
        harness.fail("install -y --download-only", 100)
        result = harness.run("autoconf")
        assert result.returncode == 100
        assert "::error::" not in result.stdout
        assert "apt-get install -y autoconf" not in harness.sudo_calls()


class TestPlaywright:
    COMMAND = ("--playwright", "playwright", "install", "chromium", "--with-deps")

    def test_skips_apt_when_playwright_misses_no_package(
        self, harness: Harness
    ) -> None:
        harness.lists.touch()
        result = harness.run(*self.COMMAND)
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls() == []

    @pytest.mark.parametrize("lists", [True, False])
    def test_installs_the_packages_that_playwright_misses(
        self, harness: Harness, lists: bool
    ) -> None:
        if lists:
            harness.lists.touch()
        harness.missing.write_text("libasound2t64\nlibstdc++6\n")
        result = harness.run(*self.COMMAND)
        assert result.returncode == 0, result.stderr
        install = "apt-get install -y --no-install-recommends"
        assert harness.sudo_calls() == [
            "apt-get check -qq",
            f"{BOUND} apt-get update",
            f"{BOUND} {install} --download-only libasound2t64 libstdc++6",
            f"{install} libasound2t64 libstdc++6",
        ]

    def test_runs_playwright_only_as_a_dry_run(self, harness: Harness) -> None:
        harness.missing.write_text("libnss3\n")
        result = harness.run(*self.COMMAND)
        assert result.returncode == 0, result.stderr
        calls = harness.playwright_log.read_text().splitlines()
        assert calls == ["install chromium --with-deps --dry-run"] * 2

    def test_stops_when_the_update_shows_that_no_package_is_missing(
        self, harness: Harness
    ) -> None:
        result = harness.run(*self.COMMAND)
        assert result.returncode == 0, result.stderr
        assert harness.sudo_calls()[-1] == f"{BOUND} apt-get update"

    def test_ends_a_mirror_stall(self, harness: Harness) -> None:
        harness.missing.write_text("libnss3\n")
        harness.stall("update", times=1)
        result = harness.run(*self.COMMAND)
        assert result.returncode == 0, result.stderr
        assert not harness.missing.exists()

    def test_fails_with_the_report_when_playwright_fails(
        self, harness: Harness
    ) -> None:
        harness.missing.touch()
        harness.fail("update", 0)
        result = harness.run(*self.COMMAND)
        assert result.returncode == 1
        assert "E: Unable to locate package libnss3" in result.stdout
        assert "::error::Playwright did not report" in result.stdout

    def test_every_ci_install_of_browser_packages_has_a_time_limit(self) -> None:
        files = [
            *(REPO / ".github" / "actions").rglob("*.yaml"),
            *(REPO / ".github" / "agents").glob("*.sh"),
            *(REPO / ".github" / "workflows").glob("*.yaml"),
            *(REPO / "integration" / "qa").glob("*.sh"),
        ]
        bounded = 0
        for file in files:
            if file == UNBOUNDED:
                continue
            lines = file.read_text().splitlines()
            code = " ".join(li for li in lines if not li.lstrip().startswith("#"))
            text = " ".join(code.replace("\\", " ").split())
            for match in re.finditer(r"--with-deps|\binstall-deps\b", text):
                before = text[max(0, match.start() - 120) : match.start()]
                assert "apt_install.sh --playwright" in before, file
                bounded += 1
        assert bounded > 0
