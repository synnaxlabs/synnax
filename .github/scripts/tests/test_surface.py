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

SCRIPT = Path(__file__).resolve().parents[1] / "surface.sh"


class Compare:
    """Runs surface.sh over two checkouts, with uv and go faked to print report.txt.
    The fake affected command prints affected.txt of the head, and fails when the head
    holds affected-fails. The fake dump command prints fail.txt and exits 3 when the
    checkout holds it."""

    def __init__(self, tmp_path: Path) -> None:
        self.base = tmp_path / "base"
        self.head = tmp_path / "head"
        self.out = tmp_path / "out"
        self.base.mkdir()
        self.head.mkdir()
        bin_dir = tmp_path / "bin"
        bin_dir.mkdir()
        uv = bin_dir / "uv"
        uv.write_text("#!/bin/sh\ncat report.txt\n")
        uv.chmod(0o755)
        go = bin_dir / "go"
        go.write_text(
            "#!/bin/sh\n"
            'case "$*" in\n'
            "*affected*)\n"
            "  [ -f ../affected-fails ] && exit 1\n"
            "  cat ../affected.txt 2>/dev/null; exit 0 ;;\n"
            "*dump*)\n"
            "  [ -f ../fail.txt ] && { cat ../fail.txt >&2; exit 3; }\n"
            "  cat ../report.txt ;;\n"
            "esac\n"
        )
        go.chmod(0o755)
        (self.base / "core").mkdir()
        (self.head / "core").mkdir()
        self.stderr = ""
        self.env = {**os.environ, "PATH": f"{bin_dir}{os.pathsep}{os.environ['PATH']}"}

    def run(self, surface: str = "driver") -> int:
        result = subprocess.run(
            [str(SCRIPT), surface, str(self.base), str(self.head), str(self.out)],
            env=self.env,
            capture_output=True,
            text=True,
        )
        self.stderr = result.stderr
        return result.returncode

    @property
    def status(self) -> str:
        return (self.out / "status").read_text().strip()


@pytest.fixture
def compare(tmp_path: Path) -> Compare:
    return Compare(tmp_path)


class TestSurface:
    def test_exits_non_zero_when_both_reports_fail(self, compare: Compare) -> None:
        assert compare.run() != 0
        assert compare.status == "error"

    def test_reports_same_when_the_reports_match(self, compare: Compare) -> None:
        (compare.base / "report.txt").write_text("a\n")
        (compare.head / "report.txt").write_text("a\n")
        assert compare.run() == 0
        assert compare.status == "same"

    def test_reports_changed_with_a_diff(self, compare: Compare) -> None:
        (compare.base / "report.txt").write_text("a\n")
        (compare.head / "report.txt").write_text("b\n")
        assert compare.run() == 0
        assert compare.status == "changed"
        assert "+b" in (compare.out / "diff").read_text()

    def test_records_an_error_and_exits_zero_when_the_base_report_fails(
        self, compare: Compare
    ) -> None:
        (compare.head / "report.txt").write_text("a\n")
        assert compare.run() == 0
        assert compare.status == "error"

    def test_writes_the_exit_status_and_output_of_a_failed_report(
        self, compare: Compare
    ) -> None:
        (compare.head / "report.txt").write_text("a\n")
        (compare.head / "affected.txt").write_text("gorp/bind.go\n")
        (compare.base / "fail.txt").write_text("no space left on device\n")
        assert compare.run("core") == 0
        diff = (compare.out / "diff").read_text()
        assert diff.startswith("The base report failed with exit status 3:\n")
        assert "no space left on device" in diff

    def test_prints_a_failed_base_report_and_exits_zero_when_its_files_fail(
        self, compare: Compare
    ) -> None:
        (compare.head / "affected.txt").write_text("gorp/bind.go\n")
        (compare.head / "report.txt").write_text("a\n")
        (compare.base / "fail.txt").write_text("no space left on device\n")
        (compare.out / "status").mkdir(parents=True)
        (compare.out / "diff").mkdir()
        assert compare.run("core") == 0
        assert "The base report failed with exit status 3:" in compare.stderr
        assert "no space left on device" in compare.stderr

    def test_exits_non_zero_when_the_head_report_fails(self, compare: Compare) -> None:
        (compare.base / "report.txt").write_text("a\n")
        assert compare.run() != 0
        assert compare.status == "error"

    @pytest.mark.parametrize("surface", ["core", "core-windows"])
    def test_reports_same_without_a_build_when_no_file_affects_the_core(
        self, compare: Compare, surface: str
    ) -> None:
        assert compare.run(surface) == 0
        assert compare.status == "same"
        assert not (compare.out / "head.txt").exists()

    def test_builds_the_core_reports_when_a_file_affects_them(
        self, compare: Compare
    ) -> None:
        (compare.head / "affected.txt").write_text("core/cmd/flags.go\n")
        (compare.base / "report.txt").write_text("a\n")
        (compare.head / "report.txt").write_text("b\n")
        assert compare.run("core") == 0
        assert compare.status == "changed"

    def test_builds_the_core_reports_when_the_affected_check_fails(
        self, compare: Compare
    ) -> None:
        (compare.head / "affected-fails").touch()
        (compare.base / "report.txt").write_text("a\n")
        (compare.head / "report.txt").write_text("b\n")
        assert compare.run("core") == 0
        assert compare.status == "changed"
