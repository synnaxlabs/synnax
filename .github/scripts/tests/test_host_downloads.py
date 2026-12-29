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
import re
import subprocess
from pathlib import Path

import pytest
from scripts_common import read_lines, stub_env, write_stubs

ROOT = Path(__file__).resolve().parents[3]
SEAT = ROOT / "infra" / "agent-runner" / "provision.sh"
CONTROL = ROOT / "infra" / "runner-fleet" / "control_provision.sh"
AGENT = ROOT / "scripts" / "runners" / "agent_install.sh"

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
