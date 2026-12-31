#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import hashlib
import re
import subprocess
from pathlib import Path

import pytest
from scripts_common import stub_env, write_files, write_stubs

ROOT = Path(__file__).resolve().parents[3]
IMAGES = ROOT / "infra" / "runner-images"
INSTALL = IMAGES / "install_linux.sh"
TEST = IMAGES / "test_linux.sh"
WINDOWS = IMAGES / "install_windows.ps1"
SEAT = ROOT / "infra" / "agent-runner" / "provision.sh"

SHA256 = hashlib.sha256(b"archive\n").hexdigest()
WRONG = "0" * 64
# Writes an archive to the file of -o. Fails on a URL that ends in "missing".
CURL = """#!/usr/bin/env bash
while [ $# -gt 0 ]; do
    if [ "$1" = -o ]; then out=$2; fi
    url=$1
    shift
done
[[ $url != *missing ]] || exit 22
echo archive > "$out"
"""


def section(script: Path, pattern: str) -> str:
    """Returns the part of the script that pattern matches."""
    match = re.search(pattern, script.read_text(), re.MULTILINE | re.DOTALL)
    assert match is not None
    return match[0]


def function(script: Path, name: str) -> str:
    return section(script, rf"^{name}\(\) \{{.*?^\}}")


def run(tmp_path: Path, script: str, **stubs: str) -> subprocess.CompletedProcess[str]:
    bin_dir = write_stubs(tmp_path / "bin", stubs)
    return subprocess.run(
        ["bash", "-c", script],
        cwd=tmp_path,
        env=stub_env(bin_dir),
        capture_output=True,
        text=True,
    )


class TestInstall:
    """Tests for install_linux.sh."""

    def test_should_check_a_hash_for_every_version(self) -> None:
        text = INSTALL.read_text()
        versions = re.findall(r"^(\w+)_VERSION=", text, re.MULTILINE)
        hashes = re.findall(r"^(\w+)_SHA256=[0-9a-f]{64}$", text, re.MULTILINE)
        assert versions == hashes
        assert text.count("\nfetch ") == len(hashes)
        for name in hashes:
            assert f'"${name}_SHA256"' in text

    def test_should_pin_the_versions_of_the_repo(self) -> None:
        text = INSTALL.read_text()
        seat = SEAT.read_text()
        for name in ("RUNNER", "BAZELISK"):
            pins = re.findall(rf"^{name}_(?:VERSION|SHA256)=.*$", text, re.MULTILINE)
            assert len(pins) == 2
            for pin in pins:
                assert f"\n{pin}\n" in seat
        gh = re.search(r"^\$GhVersion = '(.*)'$", WINDOWS.read_text(), re.MULTILINE)
        assert gh is not None
        assert f"\nGH_VERSION={gh[1]}\n" in text

    def download(
        self, tmp_path: Path, *files: tuple[str, str]
    ) -> subprocess.CompletedProcess[str]:
        """Downloads each file, a name and a SHA-256, as the script does."""
        stop = section(INSTALL, r"^if \(\(\$\{#failed.*?^fi$")
        calls = "\n".join(f"fetch https://example.com/{n} {n} {h}" for n, h in files)
        return run(
            tmp_path,
            f"set -euo pipefail\nfailed=()\n{function(INSTALL, 'fetch')}\n"
            f"{calls}\n{stop}\necho installed",
            curl=CURL,
        )

    def test_should_go_on_with_the_right_hashes(self, tmp_path: Path) -> None:
        result = self.download(tmp_path, ("gh", SHA256), ("bazel", SHA256))
        assert result.returncode == 0, result.stderr
        assert result.stdout == "installed\n"

    def test_should_show_every_bad_download(self, tmp_path: Path) -> None:
        result = self.download(
            tmp_path, ("missing", SHA256), ("gh", WRONG), ("bazel", SHA256)
        )
        assert result.returncode == 1
        assert result.stdout == ""
        assert result.stderr.splitlines() == [
            "FAILED: The download of https://example.com/missing failed",
            f"FAILED: The SHA-256 of https://example.com/gh is {SHA256}",
        ]


@pytest.mark.parametrize("script", [INSTALL, TEST])
def test_should_have_no_image_builder_variable(script: Path) -> None:
    assert not re.search(r"\{\{|\}\}", script.read_text())


class TestImageTest:
    """Tests for test_linux.sh."""

    def checks(self, tmp_path: Path, *checks: str) -> subprocess.CompletedProcess[str]:
        stop = section(TEST, r"^if \(\(\$\{#failures.*?^fi$")
        lines = "\n".join(checks)
        return run(
            tmp_path,
            f"set -uo pipefail\nfailures=()\n{function(TEST, 'check')}\n"
            f"{lines}\n{stop}",
        )

    def test_should_pass_when_each_check_passes(self, tmp_path: Path) -> None:
        result = self.checks(tmp_path, "check 'Tool' echo 1.0")
        assert result.returncode == 0, result.stderr
        assert result.stdout.splitlines() == ["    1.0", "ok: Tool"]

    def test_should_show_every_failure(self, tmp_path: Path) -> None:
        result = self.checks(
            tmp_path,
            "check 'Broken' bash -c 'echo why; echo more >&2; exit 3'",
            "check 'Silent' true",
            "check 'Missing' no-such-tool",
            "check 'Tool' echo 1.0",
        )
        assert result.returncode == 1
        lines = result.stdout.splitlines()
        assert lines[:4] == [
            "    why",
            "    more",
            "FAILED: Broken, exit code 3",
            "FAILED: Silent, no result",
        ]
        assert "FAILED: Missing, exit code 127" in lines
        assert lines[-2:] == ["ok: Tool", "Failed: Broken, Silent, Missing"]

    @pytest.mark.parametrize(
        ("address", "closed"),
        [
            ("127.0.0.53%lo:53", True),
            ("[::1]:631", True),
            ("0.0.0.0:22", False),
            ("[::]:22", False),
            ("*:9090", False),
        ],
    )
    def test_should_find_a_port_that_is_open_to_the_network(
        self, tmp_path: Path, address: str, closed: bool
    ) -> None:
        result = run(
            tmp_path,
            f"{function(TEST, 'closed_ports')}\nclosed_ports",
            ss=f"#!/usr/bin/env bash\necho 'LISTEN 0 4096 {address} 0.0.0.0:*'\n",
        )
        assert (result.returncode == 0) == closed
        assert (address in result.stdout) != closed

    def identity(
        self, tmp_path: Path, files: dict[str, str]
    ) -> subprocess.CompletedProcess[str]:
        root = write_files(
            tmp_path / "root",
            {
                "home/ubuntu/actions-runner/config.sh": "",
                "home/ubuntu/.ssh/authorized_keys": "",
                "opt/runner-telemetry/security_updates.py": "",
                "etc/environment": 'PATH="/usr/bin"\n',
                "etc/systemd/system/runner-updates.service": "",
                **files,
            },
        )
        path = section(TEST, r"^RUNNER=.*?$")
        code = f"{path}\n{function(TEST, 'no_identity')}\nno_identity {root}"
        return run(tmp_path, code)

    def test_should_accept_an_image_with_no_identity(self, tmp_path: Path) -> None:
        result = self.identity(tmp_path, {})
        assert result.returncode == 0, result.stdout
        assert result.stdout == "clean\n"

    @pytest.mark.parametrize(
        "file",
        [
            "home/ubuntu/actions-runner/.runner",
            "home/ubuntu/actions-runner/.runner_migrated",
            "home/ubuntu/actions-runner/.credentials_rsaparams",
            "home/ubuntu/actions-runner/.env",
            "home/ubuntu/.docker/config.json",
            "home/ubuntu/.ssh/authorized_keys",
            "root/.netrc",
            "root/.ssh/authorized_keys",
            "etc/github-runner.env",
            "etc/systemd/system/github-runner.service",
            "etc/systemd/system/multi-user.target.wants/actions.runner.a.service",
            "opt/runner-telemetry/runner_name.txt",
        ],
    )
    def test_should_find_a_file_of_an_identity(self, tmp_path: Path, file: str) -> None:
        result = self.identity(tmp_path, {file: "ssh-ed25519 AAAA\n"})
        assert result.returncode == 1
        assert result.stdout.splitlines() == [f"{tmp_path}/root/{file}"]

    def test_should_find_a_token_variable_and_hide_its_value(
        self, tmp_path: Path
    ) -> None:
        result = self.identity(tmp_path, {"etc/environment": "GITHUB_PAT=value\n"})
        assert result.returncode == 1
        assert result.stdout == "GITHUB_PAT=\n"
