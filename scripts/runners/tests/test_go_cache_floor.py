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
import time
from pathlib import Path

import pytest

from conftest import needs_go_cache_floor, write_df

SCRIPT = Path(__file__).resolve().parents[1] / "go-cache-floor.sh"
MIB = 1 << 20


@pytest.fixture
def cache(tmp_path: Path) -> Path:
    """A Go build cache of four 1 MiB entries, oldest first by name. The two oldest
    were used a day ago, the two newest a minute ago."""
    go_build = tmp_path / "cache/go-build/00"
    go_build.mkdir(parents=True)
    now = time.time()
    for i, age in enumerate((86400 + 1, 86400, 61, 60)):
        entry = go_build / f"entry{i}-a"
        entry.write_bytes(b"0" * MIB)
        os.utime(entry, (now - age, now - age))
    return go_build


def run(
    tmp_path: Path, free_mb: int | None, *args: str
) -> subprocess.CompletedProcess[str]:
    """Runs the script with a df that reports free_mb free on every disk, or fails
    when free_mb is None."""
    bin_dir = write_df(tmp_path / "bin", free_mb)
    env = {
        "PATH": f"{bin_dir}:{os.environ['PATH']}",
        "XDG_CACHE_HOME": str(tmp_path / "cache"),
    }
    return subprocess.run(
        ["bash", str(SCRIPT), *args],
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )


def write_ps(tmp_path: Path, *processes: tuple[int, str]) -> None:
    """Writes a ps that reports each process by its age in seconds and its command."""
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir(exist_ok=True)
    lines = "\n".join(f"{age:>7} {command}" for age, command in processes)
    ps = bin_dir / "ps"
    ps.write_text(f"#!/bin/sh\ncat << 'EOF'\n{lines}\nEOF\n")
    ps.chmod(0o755)


@needs_go_cache_floor
class TestGoCacheFloor:
    def test_should_remove_the_oldest_entries_below_the_floor(
        self, tmp_path: Path, cache: Path
    ) -> None:
        result = run(tmp_path, 1021, "1")
        assert result.returncode == 0, result.stderr
        assert sorted(p.name for p in cache.iterdir()) == ["entry3-a"]

    def test_should_keep_the_entries_used_in_the_kept_minutes(
        self, tmp_path: Path, cache: Path
    ) -> None:
        result = run(tmp_path, 1022, "1", "300")
        assert result.returncode == 0, result.stderr
        assert sorted(p.name for p in cache.iterdir()) == ["entry2-a", "entry3-a"]

    def test_should_keep_the_cache_when_the_older_entries_cannot_restore_the_floor(
        self, tmp_path: Path, cache: Path
    ) -> None:
        result = run(tmp_path, 1021, "1", "300")
        assert result.returncode == 0, result.stderr
        assert "cannot restore the floor" in result.stdout
        assert len(list(cache.iterdir())) == 4

    def test_should_keep_an_hour_of_entries_when_no_go_command_runs(
        self, tmp_path: Path, cache: Path
    ) -> None:
        write_ps(tmp_path, (90000, "systemd"), (50000, "gopher"))
        result = run(tmp_path, 1022, "1", "live")
        assert result.returncode == 0, result.stderr
        assert sorted(p.name for p in cache.iterdir()) == ["entry2-a", "entry3-a"]

    @pytest.mark.parametrize("command", ["go", "gopls", "golangci-lint", "custom-gcl"])
    def test_should_keep_the_entries_that_the_oldest_go_command_can_have_used(
        self, tmp_path: Path, cache: Path, command: str
    ) -> None:
        write_ps(tmp_path, (20, "go"), (83000, command), (90000, "systemd"))
        result = run(tmp_path, 1022, "1", "live")
        assert result.returncode == 0, result.stderr
        assert "cannot restore the floor" in result.stdout
        assert len(list(cache.iterdir())) == 4

    def test_should_keep_an_entry_that_a_go_command_uses_during_the_trim(
        self, tmp_path: Path, cache: Path
    ) -> None:
        write_ps(tmp_path)
        # sort ends only after find has listed each entry, and before the script removes
        # one.
        sort = tmp_path / "bin/sort"
        sort.write_text(
            f'#!/bin/sh\n{shutil.which("sort")} "$@" || exit\n'
            f"touch '{cache}/entry0-a'\n"
        )
        sort.chmod(0o755)
        result = run(tmp_path, 1022, "1", "live")
        assert result.returncode == 0, result.stderr
        assert sorted(p.name for p in cache.iterdir()) == [
            "entry0-a",
            "entry2-a",
            "entry3-a",
        ]

    def test_should_fail_when_df_fails(self, tmp_path: Path, cache: Path) -> None:
        result = run(tmp_path, None, "1")
        assert result.returncode != 0
        assert len(list(cache.iterdir())) == 4

    def test_should_do_nothing_without_a_go_cache(self, tmp_path: Path) -> None:
        result = run(tmp_path, 0, "1")
        assert result.returncode == 0, result.stderr
