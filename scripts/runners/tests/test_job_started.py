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

SCRIPT = Path(__file__).resolve().parents[1] / "job-started.sh"


def run(env: dict[str, str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["bash", str(SCRIPT)], env=env, capture_output=True, text=True, check=False
    )


MIB = 1 << 20


@pytest.fixture
def cache(tmp_path: Path) -> Path:
    """A Go build cache of four 1 MiB entries, oldest first by name."""
    go_build = tmp_path / "cache/go-build/00"
    go_build.mkdir(parents=True)
    for i in range(4):
        entry = go_build / f"entry{i}-a"
        entry.write_bytes(b"0" * MIB)
        os.utime(entry, (1000 + i, 1000 + i))
    return go_build


def with_free_mb(tmp_path: Path, free_mb: int | None) -> dict[str, str]:
    """An environment whose df reports free_mb free on every disk, or fails when
    free_mb is None."""
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    df = bin_dir / "df"
    df.write_text(
        "#!/bin/sh\nexit 1\n"
        if free_mb is None
        else "#!/bin/sh\n"
        "echo 'Filesystem 1048576-blocks Used Available Capacity Mounted'\n"
        f"echo '/dev/root 100 0 {free_mb} 0% /'\n"
    )
    df.chmod(0o755)
    return {
        "PATH": f"{bin_dir}:{os.environ['PATH']}",
        "RUNNER_TEMP": str(tmp_path / "_temp"),
        "GITHUB_ENV": str(tmp_path / "github_env"),
        "XDG_CACHE_HOME": str(tmp_path / "cache"),
        "JOB_FREE_FLOOR_GB": "1",
    }


class TestJobStarted:
    def test_should_put_the_docker_config_and_go_scratch_in_the_runner_temp_folder(
        self, tmp_path: Path
    ) -> None:
        github_env = tmp_path / "github_env"
        github_env.write_text("EARLIER=1\n")
        temp = tmp_path / "_temp"
        result = run({"RUNNER_TEMP": str(temp), "GITHUB_ENV": str(github_env)})
        assert result.returncode == 0, result.stderr
        assert github_env.read_text() == (
            f"EARLIER=1\nDOCKER_CONFIG={temp}/docker\nGOTMPDIR={temp}/gotmp\n"
        )
        assert (temp / "gotmp").is_dir()

    def test_should_fail_the_job_without_a_runner_temp_folder(
        self, tmp_path: Path
    ) -> None:
        github_env = tmp_path / "github_env"
        result = run({"GITHUB_ENV": str(github_env)})
        assert result.returncode != 0
        assert not github_env.exists()

    def test_should_keep_the_go_cache_while_the_floor_is_met(
        self, tmp_path: Path, cache: Path
    ) -> None:
        result = run(with_free_mb(tmp_path, 1024))
        assert result.returncode == 0, result.stderr
        assert len(list(cache.iterdir())) == 4

    def test_should_remove_the_oldest_go_cache_entries_below_the_floor(
        self, tmp_path: Path, cache: Path
    ) -> None:
        result = run(with_free_mb(tmp_path, 1022))
        assert result.returncode == 0, result.stderr
        assert sorted(p.name for p in cache.iterdir()) == ["entry2-a", "entry3-a"]

    def test_should_keep_the_go_cache_when_it_cannot_restore_the_floor(
        self, tmp_path: Path, cache: Path
    ) -> None:
        result = run(with_free_mb(tmp_path, 1000))
        assert result.returncode == 0, result.stderr
        assert "cannot restore the floor" in result.stdout
        assert len(list(cache.iterdir())) == 4

    def test_should_warn_and_keep_the_go_cache_when_df_fails(
        self, tmp_path: Path, cache: Path
    ) -> None:
        result = run(with_free_mb(tmp_path, None))
        assert result.returncode == 0, result.stderr
        assert "::warning::The Go build cache trim failed" in result.stdout
        assert len(list(cache.iterdir())) == 4
