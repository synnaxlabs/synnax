#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import hashlib
import json
import os
import re
import shutil
import subprocess
from pathlib import Path

import pytest
from scripts_common import read_lines, stub_env, write_stubs

ROOT = Path(__file__).resolve().parents[3]
SEAT = ROOT / "infra" / "agent-runner" / "provision.sh"
CONTROL = ROOT / "infra" / "runner-fleet" / "control_provision.sh"
AGENT = ROOT / "scripts" / "runners" / "agent_install.sh"
WINDOWS_AGENT = ROOT / "scripts" / "runners" / "agent_install.ps1"
CORE = ROOT / "scripts" / "runners" / "core.ps1"
SCRATCH = ROOT / "scripts" / "runners" / "nvme-scratch.ps1"
IMAGE = ROOT / "infra" / "runner-images" / "install_windows.ps1"
IMAGE_TEST = ROOT / "infra" / "runner-images" / "test_windows.ps1"
ZSTD = ROOT / ".github" / "actions" / "setup-zstd" / "action.yaml"

DATA = b"archive\n"
SHA256 = hashlib.sha256(DATA).hexdigest()
WRONG = "0" * 64

# Writes $DATA to the file of -o, or answers with $RELEASE when there is none. Fails as
# curl -f does on a 404 when $DATA is empty.
CURL = """#!/usr/bin/env bash
while [ $# -gt 0 ]; do
    if [ "$1" = -o ]; then out=$2; fi
    shift
done
if [ -z "${out:-}" ]; then
    printf '%s' "$RELEASE"
    exit 0
fi
[ -n "$DATA" ] || exit 22
printf '%s\\n' "$DATA" > "$out"
"""
# Notes that the script went on to use the download.
TAR = """#!/usr/bin/env bash
echo used >> "$LOG"
"""

# In CI, a missing pwsh fails the tests.
needs_pwsh = pytest.mark.skipif(
    shutil.which("pwsh") is None and "CI" not in os.environ, reason="needs pwsh"
)
# Prints each syntax error of $SCRIPT.
PARSE = """
$errors = $null
[Management.Automation.Language.Parser]::ParseFile(
    $env:SCRIPT, [ref]$null, [ref]$errors) | Out-Null
$errors | ForEach-Object { "$($_.Extent.StartLineNumber): $($_.Message)" }
"""
# Serves $SERVED as each download and as the one file of each archive. Linux has no
# Unblock-File.
POWERSHELL_STUBS = """
$ErrorActionPreference = 'Stop'
function Invoke-WebRequest($Uri, $OutFile, [switch]$UseBasicParsing) {
    Copy-Item $env:SERVED $OutFile
}
function Expand-Archive($Path, $DestinationPath, [switch]$Force) {
    New-Item -ItemType Directory -Force $DestinationPath | Out-Null
    Copy-Item $env:SERVED (Join-Path $DestinationPath 'served.exe')
}
function Unblock-File {}
"""
# Notes that it ran, and answers as the Core does.
SERVED = """#!/usr/bin/env bash
echo used >> "$LOG"
echo "Synnax 0.62.0"
"""


def section(script: Path, pattern: str) -> str:
    """Returns the part of the script that pattern matches."""
    match = re.search(pattern, script.read_text(), re.MULTILINE | re.DOTALL)
    assert match is not None
    return match[0]


def run(
    tmp_path: Path, script: str, data: str = "archive", release: str = ""
) -> tuple[subprocess.CompletedProcess[str], bool]:
    """Runs script with a stub curl that serves data, and tells if it used the file."""
    bin_dir = write_stubs(tmp_path / "bin", {"curl": CURL, "tar": TAR})
    log = tmp_path / "log"
    result = subprocess.run(
        ["bash", "-c", f"set -euo pipefail\n{script}"],
        env=stub_env(
            bin_dir, DATA=data, RELEASE=release, LOG=str(log), TMPDIR=str(tmp_path)
        ),
        capture_output=True,
        text=True,
    )
    return result, read_lines(log) == ["used"]


@pytest.mark.parametrize("script", [SEAT, CONTROL])
class TestFetch:
    """Tests for the fetch function of the scripts that set up a host."""

    def fetch(
        self, tmp_path: Path, script: Path, sha256: str, data: str = "archive"
    ) -> tuple[subprocess.CompletedProcess[str], bool]:
        function = section(script, r"^fetch\(\) \{.*?^\}")
        file = tmp_path / "file"
        return run(
            tmp_path,
            f"{function}\nfetch https://example.com/file {file} {sha256}\ntar",
            data,
        )

    def test_should_go_on_with_the_right_hash(
        self, tmp_path: Path, script: Path
    ) -> None:
        result, used = self.fetch(tmp_path, script, SHA256)
        assert result.returncode == 0, result.stderr
        assert used

    def test_should_stop_on_a_wrong_hash(self, tmp_path: Path, script: Path) -> None:
        result, used = self.fetch(tmp_path, script, WRONG)
        assert result.returncode != 0
        assert not used

    def test_should_stop_on_a_failed_download(
        self, tmp_path: Path, script: Path
    ) -> None:
        result, used = self.fetch(tmp_path, script, SHA256, data="")
        assert result.returncode != 0
        assert not used

    def test_should_pin_a_hash_for_every_version(self, script: Path) -> None:
        text = script.read_text()
        versions = set(re.findall(r"^(\w+)_VERSION=", text, re.MULTILINE))
        hashes = set(re.findall(r"^(\w+)_SHA256=[0-9a-f]{64}$", text, re.MULTILINE))
        # npm checks pnpm against the registry.
        assert versions - {"PNPM"} == hashes - {"GH_KEY", "NODE_KEY"}
        for name in hashes:
            assert f'"${name}_SHA256"' in text


class TestAgentInstall:
    """Tests for the uv download of agent_install.sh."""

    def install(
        self, tmp_path: Path, sha256: str
    ) -> tuple[subprocess.CompletedProcess[str], bool]:
        block = section(AGENT, r"^if \[\[ ! -x \$dir/uv \]\].*?^fi$")
        block = block.replace("/tmp/uv.tgz", str(tmp_path / "uv.tgz"))
        return run(
            tmp_path,
            f"dir={tmp_path} uv=https://example.com uv_sha256={sha256}\n{block}",
        )

    def test_should_install_uv_with_the_right_hash(self, tmp_path: Path) -> None:
        result, used = self.install(tmp_path, SHA256)
        assert result.returncode == 0, result.stderr
        assert used

    def test_should_stop_on_a_wrong_hash(self, tmp_path: Path) -> None:
        result, used = self.install(tmp_path, WRONG)
        assert result.returncode != 0
        assert not used


class TestControlUpdate:
    """Tests for the runner download of control-update.sh."""

    def update(
        self, tmp_path: Path, digest: str | None
    ) -> tuple[subprocess.CompletedProcess[str], bool]:
        # Stops before the first write to /opt.
        block = section(CONTROL, r"^release=\$\(curl.*?(?=^new=\$\(mktemp)")
        asset = {"name": "actions-runner-linux-x64-2.400.0.tar.gz", "digest": digest}
        release = json.dumps({"tag_name": "v2.400.0", "assets": [asset]})
        return run(
            tmp_path, f"install={tmp_path}/runner\n{block}\ntar", release=release
        )

    def test_should_go_on_with_the_digest_of_the_release(self, tmp_path: Path) -> None:
        result, used = self.update(tmp_path, f"sha256:{SHA256}")
        assert result.returncode == 0, result.stderr
        assert used

    @pytest.mark.parametrize("digest", [f"sha256:{WRONG}", None])
    def test_should_stop_on_a_wrong_or_missing_digest(
        self, tmp_path: Path, digest: str | None
    ) -> None:
        result, used = self.update(tmp_path, digest)
        assert result.returncode != 0
        assert not used


class TestRunnerImage:
    """Tests for the versions that the image of the Windows runners pins."""

    def pins(self, suffix: str, value: str) -> dict[str, str]:
        found = re.findall(
            rf"^\$(\w+){suffix} = '({value})'$", IMAGE.read_text(), re.MULTILINE
        )
        return dict(found)

    def test_should_check_a_hash_for_every_version(self) -> None:
        hashes = self.pins("Sha256", "[0-9a-f]{64}")
        # The URL of Visual Studio names its release.
        assert self.pins("Version", "[^']+").keys() == hashes.keys() - {"Vs"}
        text = IMAGE.read_text()
        used = re.findall(r"= Get-Download .* \$(\w+)Sha256$", text, re.MULTILINE)
        assert sorted(used) == sorted(hashes)

    def test_should_pin_the_versions_of_the_repo(self) -> None:
        versions = self.pins("Version", "[^']+")
        seat = SEAT.read_text()
        assert f"\nRUNNER_VERSION={versions['Runner']}\n" in seat
        assert f"\nBAZELISK_VERSION={versions['Bazelisk']}\n" in seat
        assert f"zstandard --version={versions['Zstd']}." in ZSTD.read_text()
        python = (ROOT / ".python-version").read_text().strip()
        assert versions["Python"].startswith(f"{python}.")

    def test_should_keep_bazelisk_out_of_its_wrapper_folder(self) -> None:
        folder = re.search(r"^\$Tools = '(.*)'$", IMAGE.read_text(), re.MULTILINE)
        assert folder is not None
        assert folder[1].rpartition("\\")[2].lower() != "tools"

    def test_should_put_bazel_in_the_folder_on_the_fast_disk(self) -> None:
        base = re.search(
            r"'startup --output_base=(.*)'$", IMAGE.read_text(), re.MULTILINE
        )
        assert base is not None
        link = base[1].replace("/", "\\")
        assert f"@('{link}', 'D:" in SCRATCH.read_text()

    @pytest.mark.parametrize("script", [IMAGE, IMAGE_TEST])
    def test_should_have_no_image_builder_variable(self, script: Path) -> None:
        assert not re.search(r"\{\{|\}\}", script.read_text())


def powershell(
    tmp_path: Path, script: str, **values: str
) -> subprocess.CompletedProcess[str]:
    file = tmp_path / "script.ps1"
    file.write_text(script)
    return subprocess.run(
        ["pwsh", "-NoProfile", "-NonInteractive", "-File", str(file)],
        env={**os.environ, **values},
        capture_output=True,
        text=True,
    )


@needs_pwsh
class TestPowerShell:
    """Tests for the downloads of the PowerShell scripts."""

    def serve(self, tmp_path: Path) -> tuple[dict[str, str], str]:
        """Returns the environment that serves a download, and its hash."""
        served = tmp_path / "served"
        served.write_text(SERVED)
        served.chmod(0o755)
        env = {
            "SERVED": str(served),
            "LOG": str(tmp_path / "log"),
            "TEMP": str(tmp_path),
        }
        return env, hashlib.sha256(served.read_bytes()).hexdigest()

    @pytest.mark.parametrize("script", [WINDOWS_AGENT, CORE, IMAGE, IMAGE_TEST])
    def test_should_parse(self, tmp_path: Path, script: Path) -> None:
        result = powershell(tmp_path, PARSE, SCRIPT=str(script))
        assert result.returncode == 0, result.stderr
        assert result.stdout == ""

    def install_agent(
        self, tmp_path: Path, sha256: str | None = None
    ) -> tuple[subprocess.CompletedProcess[str], bool]:
        env, served = self.serve(tmp_path)
        pattern = r"^if \(-not \(Test-Path \(Join-Path \$Dir 'uv\.exe'\)\)\) \{.*?^\}"
        block = section(WINDOWS_AGENT, pattern)
        dir = tmp_path / "agent"
        dir.mkdir()
        result = powershell(
            tmp_path,
            f"{POWERSHELL_STUBS}\n$Dir = '{dir}'\n$Uv = 'https://example.com'\n"
            f"$UvSha256 = '{sha256 or served}'\n{block}",
            **env,
        )
        return result, (dir / "served.exe").exists()

    def test_should_unpack_uv_with_the_right_hash(self, tmp_path: Path) -> None:
        result, unpacked = self.install_agent(tmp_path)
        assert result.returncode == 0, result.stderr
        assert unpacked

    def test_should_not_unpack_uv_with_a_wrong_hash(self, tmp_path: Path) -> None:
        result, unpacked = self.install_agent(tmp_path, WRONG)
        assert result.returncode != 0
        assert "SHA-256" in result.stderr
        assert not unpacked

    def download_tool(
        self, tmp_path: Path, sha256: str | None = None
    ) -> subprocess.CompletedProcess[str]:
        env, served = self.serve(tmp_path)
        block = section(IMAGE, r"^function Get-Download.*?^\}")
        return powershell(
            tmp_path,
            f"{POWERSHELL_STUBS}\n$Downloads = '{tmp_path}'\n{block}\n"
            f"Get-Download 'https://example.com/tool.exe' '{sha256 or served}'",
            **env,
        )

    def test_should_return_an_image_tool_with_the_right_hash(
        self, tmp_path: Path
    ) -> None:
        result = self.download_tool(tmp_path)
        assert result.returncode == 0, result.stderr
        assert result.stdout.strip() == str(tmp_path / "tool.exe")

    def test_should_stop_on_an_image_tool_with_a_wrong_hash(
        self, tmp_path: Path
    ) -> None:
        result = self.download_tool(tmp_path, WRONG)
        assert result.returncode != 0
        assert "SHA-256" in result.stderr

    @pytest.mark.parametrize(
        ("version", "file"),
        [
            ("2.57.0.windows.1", "Git-2.57.0-64-bit.exe"),
            ("2.56.1.windows.2", "Git-2.56.1.2-64-bit.exe"),
            ("2.56.1.windows.10", "Git-2.56.1.10-64-bit.exe"),
        ],
    )
    def test_should_name_the_git_installer_as_its_release_does(
        self, tmp_path: Path, version: str, file: str
    ) -> None:
        block = section(IMAGE, r"^function Get-GitFile.*?^\}")
        result = powershell(tmp_path, f"{block}\nGet-GitFile '{version}'")
        assert result.returncode == 0, result.stderr
        assert result.stdout.strip() == file

    def check_image(self, tmp_path: Path, check: str) -> str:
        block = section(IMAGE_TEST, r"^function Test-Image.*?^\}")
        result = powershell(
            tmp_path,
            f"$ErrorActionPreference = 'Stop'\n$failures = @()\n{block}\n"
            f"Test-Image 'Tool' {{ {check} }}\n\"failures: $failures\"",
        )
        assert result.returncode == 0, result.stderr
        return result.stdout

    @pytest.mark.parametrize(
        ("check", "reason"),
        [
            ("sh -c 'echo why; echo more; exit 3'", "exit code 3"),
            ("'why'; 'more'; throw 'stopped'", "stopped"),
        ],
    )
    def test_should_show_the_output_of_a_failed_image_check(
        self, tmp_path: Path, check: str, reason: str
    ) -> None:
        assert self.check_image(tmp_path, check).splitlines() == [
            "    why",
            "    more",
            f"FAILED: Tool, {reason}",
            "failures: Tool",
        ]

    def test_should_fail_an_image_check_with_no_output(self, tmp_path: Path) -> None:
        assert self.check_image(tmp_path, "").splitlines() == [
            "FAILED: Tool, no result",
            "failures: Tool",
        ]

    def test_should_pass_an_image_check(self, tmp_path: Path) -> None:
        assert self.check_image(tmp_path, "sh -c 'echo 1.0'").splitlines() == [
            "    1.0",
            "ok: Tool",
            "failures: ",
        ]

    @pytest.mark.parametrize(("code", "passed"), [(0, True), (3010, True), (5, False)])
    def test_should_show_the_log_of_a_failed_image_installer(
        self, tmp_path: Path, code: int, passed: bool
    ) -> None:
        block = section(IMAGE, r"^function Install-Program.*?^\}")
        result = powershell(
            tmp_path,
            f"$ErrorActionPreference = 'Stop'\n"
            # Linux keeps only the low byte of an exit code.
            f"function Start-Process($File, $ArgumentList, [switch]$Wait, "
            f"[switch]$PassThru) {{\n"
            f"    $log = New-Item (Join-Path $env:TEMP 'setup.log') -Value 'why'\n"
            # The clock of the file system can be behind Get-Date.
            f"    $log.LastWriteTime = (Get-Date).AddMinutes(1)\n"
            f"    [PSCustomObject]@{{ ExitCode = {code} }}\n}}\n"
            f"{block}\nInstall-Program 'setup.exe' '/quiet'",
            TEMP=str(tmp_path),
        )
        assert (result.returncode == 0) == passed, result.stderr
        assert ("why" in result.stdout.splitlines()) != passed
        assert ("setup.exe failed with 5" in result.stderr) != passed

    def download_core(
        self, tmp_path: Path, version: str, sha256: str | None = None
    ) -> tuple[subprocess.CompletedProcess[str], bool]:
        env, served = self.serve(tmp_path)
        result = powershell(
            tmp_path,
            f"{POWERSHELL_STUBS}\n$Step = 'download'\n$Url = 'https://example.com'\n"
            f"$Version = '{version}'\n$Sha256 = '{sha256 or served}'\n. '{CORE}'",
            **env,
        )
        return result, read_lines(tmp_path / "log") == ["used"]

    @pytest.mark.parametrize("version", ["0.62.0", ""])
    def test_should_run_a_core_with_the_right_hash(
        self, tmp_path: Path, version: str
    ) -> None:
        result, used = self.download_core(tmp_path, version)
        assert result.returncode == 0, result.stderr
        assert "Downloaded Synnax 0.62.0" in result.stdout
        assert used

    @pytest.mark.parametrize("version", ["0.62.0", ""])
    def test_should_not_run_a_core_with_a_wrong_hash(
        self, tmp_path: Path, version: str
    ) -> None:
        result, used = self.download_core(tmp_path, version, WRONG)
        assert result.returncode != 0
        assert "SHA-256" in result.stderr
        assert not used
