#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import gzip
import hashlib
import io
import os
import re
import shutil
import subprocess
import tarfile
from pathlib import Path

import pytest

SCRIPT = Path(__file__).resolve().parents[2] / "actions" / "setup-uv" / "download.sh"
_match = re.search(r"^version=(\S+)$", SCRIPT.read_text(), re.MULTILINE)
assert _match is not None
VERSION = _match[1]
FILE = "uv-x86_64-unknown-linux-gnu.tar.gz"
MIRROR = f"releases.astral.sh/github/uv/releases/download/{VERSION}"
GITHUB = f"github.com/astral-sh/uv/releases/download/{VERSION}"

# Serves $SERVE_DIR/<url without the scheme>, or fails as curl -f does on a 404.
CURL = """#!/usr/bin/env bash
echo "${@: -1}" >> "$CURL_LOG"
while [ $# -gt 1 ]; do
  if [ "$1" = -o ]; then out=$2; fi
  shift
done
src="$SERVE_DIR/${1#https://}"
[ -f "$src" ] || exit 22
cp "$src" "$out"
"""


def archive() -> bytes:
    """Returns the same bytes on every call, so the pinned checksum matches. gzip
    would otherwise stamp the current second into its header."""
    buf = io.BytesIO()
    with (
        gzip.GzipFile(fileobj=buf, mode="wb", mtime=0) as gz,
        tarfile.open(fileobj=gz, mode="w") as tar,
    ):
        for name in ("uv", "uvx"):
            data = f"#!/bin/sh\necho {name}\n".encode()
            info = tarfile.TarInfo(f"uv-x86_64-unknown-linux-gnu/{name}")
            info.size = len(data)
            info.mode = 0o755
            tar.addfile(info, io.BytesIO(data))
    return buf.getvalue()


class Harness:
    """Runs a copy of download.sh as a Linux x64 runner with a stub curl first on PATH.
    The copy pins the checksum of the archive that serve() serves."""

    def __init__(self, path: Path) -> None:
        action = path / "action"
        action.mkdir()
        self.script = action / "download.sh"
        shutil.copy(SCRIPT, self.script)
        digest = hashlib.sha256(archive()).hexdigest()
        (action / "uv.sha256").write_text(f"{digest}  {FILE}\n")
        bin_dir = path / "bin"
        bin_dir.mkdir()
        (bin_dir / "curl").write_text(CURL)
        (bin_dir / "curl").chmod(0o755)
        self.serve_dir = path / "serve"
        self.cache = path / "cache"
        self.output = path / "output"
        self.output.touch()
        self.curl_log = path / "curl.log"
        self.dir = self.cache / "uv" / VERSION / "x86_64"
        self.env = {
            **os.environ,
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "SERVE_DIR": str(self.serve_dir),
            "CURL_LOG": str(self.curl_log),
            "RUNNER_ARCH": "X64",
            "RUNNER_OS": "Linux",
            "RUNNER_TOOL_CACHE": str(self.cache),
            "GITHUB_OUTPUT": str(self.output),
        }

    def serve(self, host: str, data: bytes | None = None) -> None:
        directory = self.serve_dir / host
        directory.mkdir(parents=True)
        (directory / FILE).write_bytes(archive() if data is None else data)

    def run(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(self.script)], env=self.env, capture_output=True, text=True
        )

    def requests(self) -> list[str]:
        if not self.curl_log.exists():
            return []
        return self.curl_log.read_text().splitlines()


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestDownload:
    """download.sh puts uv in the tool cache from the first host that serves it."""

    def test_should_install_uv_from_the_mirror(self, harness: Harness) -> None:
        harness.serve(MIRROR)
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert (harness.dir / "uv").exists()
        assert (harness.dir / "uvx").exists()
        assert harness.dir.with_name("x86_64.complete").exists()
        assert harness.output.read_text() == f"version={VERSION}\n"
        assert all(r.startswith(f"https://{MIRROR}/") for r in harness.requests())

    def test_should_fall_back_to_github_when_the_mirror_fails(
        self, harness: Harness
    ) -> None:
        harness.serve(GITHUB)
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert (harness.dir / "uv").exists()
        assert harness.requests()[-1] == f"https://{GITHUB}/{FILE}"

    def test_should_fail_when_every_host_fails(self, harness: Harness) -> None:
        result = harness.run()
        assert result.returncode != 0
        assert "Failed to download" in result.stdout
        assert not harness.dir.with_name("x86_64.complete").exists()

    def test_should_fail_on_a_checksum_mismatch(self, harness: Harness) -> None:
        harness.serve(MIRROR, data=b"changed")
        result = harness.run()
        assert result.returncode != 0
        assert not harness.dir.with_name("x86_64.complete").exists()

    def test_should_fail_without_a_pinned_checksum(self, harness: Harness) -> None:
        harness.env["RUNNER_ARCH"] = "ARM64"
        result = harness.run()
        assert result.returncode != 0
        assert "No pinned checksum" in result.stdout
        assert harness.requests() == []

    def test_should_skip_the_download_when_uv_is_cached(self, harness: Harness) -> None:
        harness.dir.mkdir(parents=True)
        harness.dir.with_name("x86_64.complete").touch()
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.requests() == []
        assert harness.output.read_text() == f"version={VERSION}\n"
