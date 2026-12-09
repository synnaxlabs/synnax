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
from collections.abc import Iterator
from pathlib import Path

import pytest

SCRIPT = Path(__file__).resolve().parents[1] / "disk-floor.sh"
# No disk has this much free, so the floor is never met.
UNREACHABLE_GB = 1 << 30


def run(floor_gb: int, home: Path) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["bash", str(SCRIPT), str(floor_gb), str(home)],
        env={**os.environ, "TMPDIR": str(home / "tmp")},
        capture_output=True,
        text=True,
        check=False,
    )


@pytest.fixture
def home(tmp_path: Path) -> Path:
    for d in (
        "actions-runner/_work/_temp/gotmp/go-build1",
        "actions-runner/_work/synnax",
        ".cache/go-build/00",
        ".cache/golangci-lint",
        ".cache/bazel",
        "tmp/go-build2",
        "tmp/kept",
    ):
        (tmp_path / d).mkdir(parents=True)
    (tmp_path / "actions-runner/_work/_temp/event.json").write_text("{}")
    return tmp_path


@pytest.fixture
def worker(home: Path) -> Iterator[None]:
    script = home / "actions-runner/bin.2.338.2/Runner.Worker"
    script.parent.mkdir()
    script.write_text("sleep 30\n")
    p = subprocess.Popen(["bash", str(script)])
    yield
    p.kill()
    p.wait()


class TestDiskFloor:
    def test_should_do_nothing_while_the_floor_is_met(self, home: Path) -> None:
        result = run(0, home)
        assert result.returncode == 0, result.stderr
        assert result.stdout == ""
        assert (home / "actions-runner/_work/_temp/gotmp/go-build1").is_dir()
        assert (home / ".cache/go-build/00").is_dir()
        assert (home / "tmp/go-build2").is_dir()

    def test_should_remove_job_scratch_and_the_go_caches_below_the_floor(
        self, home: Path
    ) -> None:
        result = run(UNREACHABLE_GB, home)
        assert result.returncode == 0, result.stderr
        assert list((home / "actions-runner/_work/_temp").iterdir()) == []
        assert not (home / "tmp/go-build2").exists()
        assert (home / "tmp/kept").is_dir()
        assert list((home / ".disk-floor-trash").iterdir()) == []
        assert not (home / ".cache/go-build").exists()
        assert not (home / ".cache/golangci-lint").exists()
        assert (home / ".cache/bazel").is_dir()
        assert (home / "actions-runner/_work/synnax").is_dir()

    @pytest.mark.usefixtures("worker")
    def test_should_keep_everything_while_a_job_runs(self, home: Path) -> None:
        result = run(UNREACHABLE_GB, home)
        assert result.returncode == 0, result.stderr
        assert (home / "actions-runner/_work/_temp/gotmp/go-build1").is_dir()
        assert (home / ".cache/go-build/00").is_dir()
        assert (home / "tmp/go-build2").is_dir()
