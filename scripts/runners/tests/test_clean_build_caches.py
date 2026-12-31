#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import re
import subprocess
import sys
from collections.abc import Iterator
from pathlib import Path

import pytest

SCRIPT = (
    Path(__file__).resolve().parents[3] / "integration/scripts/clean_build_caches.sh"
)

# The script reads free space with GNU df. With a target of 0 GB it stops after the
# scratch step, before it cleans any real cache.
pytestmark = pytest.mark.skipif(
    sys.platform != "linux", reason="the script runs only on Linux bots"
)


def run(tmp: Path) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["bash", str(SCRIPT), "0"],
        env={**os.environ, "TMPDIR": str(tmp)},
        capture_output=True,
        text=True,
        check=False,
    )


@pytest.fixture
def tmp(tmp_path: Path) -> Iterator[Path]:
    (tmp_path / "go-build1/b001").mkdir(parents=True)
    (tmp_path / "go-build1/b001/_pkg_.a").write_bytes(b"\0" * (2 << 20))
    (tmp_path / "kept").mkdir()
    yield tmp_path
    for d in tmp_path.rglob("*"):
        if d.is_dir():
            d.chmod(0o755)


class TestCleanBuildCaches:
    def test_should_remove_leaked_go_build_scratch(self, tmp: Path) -> None:
        result = run(tmp)
        assert result.returncode == 0, result.stderr
        assert not (tmp / "go-build1").exists()
        assert (tmp / "kept").is_dir()
        assert re.search(r"go-build1 +freed [23]MB", result.stdout)

    @pytest.mark.skipif(os.geteuid() == 0, reason="root can remove any folder")
    def test_should_report_scratch_it_cannot_remove(self, tmp: Path) -> None:
        (tmp / "go-build1/b001").chmod(0o555)
        result = run(tmp)
        assert result.returncode == 0, result.stderr
        assert (tmp / "go-build1/b001/_pkg_.a").exists()
        assert "could not remove" in result.stdout
        assert "freed" not in result.stdout
