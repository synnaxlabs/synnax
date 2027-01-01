#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path

import pytest
from scripts_common import read_lines, stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "runner_core_source.sh"

RUNS = "https://github.com/synnaxlabs/synnax/actions/runs"
LINK = "https://artifacts.example.com/core.zip?sig=abc%3D&se=1"
DIGEST = "sha256:abc123"
TEST = f"synnax-core-windows 9 {DIGEST}"
RELEASED = "synnax-core-tag-v0.62.0-windows 10 sha256:def456"
DESKTOP = f"synnax-core-v0.62.0-windows 11 {DIGEST}"

# Prints the artifacts or the digest that the test gives, as the jq filters of the
# script would.
GH = """#!/usr/bin/env bash
echo "gh $1 $2 $3" >> "$LOG"
cat "$CORES"
"""

# Prints the redirect that the test gives, as curl does for its --write-out.
CURL = """#!/usr/bin/env bash
echo "curl ${@: -1}" >> "$LOG"
printf '%s' "$REDIRECT"
"""


def source(
    tmp_path: Path, core: str, cores: tuple[str, ...] = (), redirect: str = LINK
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    bin_dir = write_stubs(tmp_path / "bin", {"gh": GH, "curl": CURL})
    cores_file = tmp_path / "cores"
    cores_file.write_text("".join(f"{c}\n" for c in cores))
    log = tmp_path / "log"
    result = subprocess.run(
        [str(SCRIPT), core],
        env=stub_env(
            bin_dir,
            LOG=str(log),
            CORES=str(cores_file),
            REDIRECT=redirect,
            GITHUB_REPOSITORY="synnaxlabs/synnax",
            GH_TOKEN="token",
        ),
        capture_output=True,
        text=True,
    )
    calls = read_lines(log)
    return result, calls


class TestRunnerCoreSource:
    """Tests for finding the Core binary that a release version or a run URL names."""

    @pytest.mark.parametrize("version", ["0.61.0", "0.62.0-rc.1"])
    def test_should_give_the_binary_of_a_release(
        self, tmp_path: Path, version: str
    ) -> None:
        result, calls = source(tmp_path, version, cores=(DIGEST,))
        assert result.returncode == 0
        assert result.stdout.splitlines() == [
            "Url=https://github.com/synnaxlabs/synnax/releases/download/"
            f"core/v{version}/synnax-v{version}-windows.exe",
            f"Version={version}",
            "Sha256=abc123",
        ]
        assert calls == [
            f"gh api repos/synnaxlabs/synnax/releases/tags/core/v{version} --jq"
        ]

    @pytest.mark.parametrize("url", [f"{RUNS}/123", f"{RUNS}/123/job/456?pr=7"])
    def test_should_give_the_artifact_of_a_run_or_a_job(
        self, tmp_path: Path, url: str
    ) -> None:
        result, calls = source(tmp_path, url, cores=(TEST,))
        assert result.returncode == 0
        assert result.stdout.splitlines() == [
            f"Url={LINK}",
            "Version=",
            "Sha256=abc123",
        ]
        assert calls == [
            "gh api --paginate repos/synnaxlabs/synnax/actions/runs/123/artifacts",
            "curl https://api.github.com/repos/synnaxlabs/synnax/actions/artifacts/9"
            "/zip",
        ]

    def test_should_give_the_released_core_of_a_release_run(
        self, tmp_path: Path
    ) -> None:
        result, calls = source(tmp_path, f"{RUNS}/123", cores=(TEST, RELEASED))
        assert result.returncode == 0
        assert calls[-1].endswith("/artifacts/10/zip")
        assert result.stdout.splitlines()[-1] == "Sha256=def456"

    @pytest.mark.parametrize(
        ("core", "cores"),
        [
            ("0.61.0", ()),
            ("0.61.0", ("null",)),
            (f"{RUNS}/123", ("synnax-core-windows 9 null",)),
        ],
    )
    def test_should_fail_without_a_digest(
        self, tmp_path: Path, core: str, cores: tuple[str, ...]
    ) -> None:
        result, _ = source(tmp_path, core, cores=cores)
        assert result.returncode == 1
        assert "gave no SHA-256" in result.stderr
        assert result.stdout == ""

    @pytest.mark.parametrize("cores", [(), (TEST, DESKTOP)])
    def test_should_fail_unless_the_run_has_one_artifact(
        self, tmp_path: Path, cores: tuple[str, ...]
    ) -> None:
        result, _ = source(tmp_path, f"{RUNS}/123", cores=cores)
        assert result.returncode == 1
        assert f"Run 123 has {len(cores)} Windows Core artifacts" in result.stderr
        assert result.stdout == ""

    def test_should_fail_without_a_download_link(self, tmp_path: Path) -> None:
        result, _ = source(tmp_path, f"{RUNS}/123", cores=(TEST,), redirect="")
        assert result.returncode == 1
        assert "no download link for artifact 9" in result.stderr
        assert result.stdout == ""

    @pytest.mark.parametrize("core", ["latest", "v0.61.0", "123", "0.61"])
    def test_should_fail_on_any_other_input(self, tmp_path: Path, core: str) -> None:
        result, calls = source(tmp_path, core)
        assert result.returncode == 1
        assert "not a release version" in result.stderr
        assert calls == []
