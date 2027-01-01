#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import subprocess
import sys
import time
from pathlib import Path

import pytest

from clean_caches import clean

SCRIPT = Path(__file__).resolve().parents[1] / "clean_caches.py"
HOUR = 3600
DAY = 24 * HOUR
NOW = 1_800_000_000.0


def age(path: Path, seconds: float) -> None:
    """Sets the last change of a path and everything in it."""
    for folder, _, files in os.walk(path, topdown=False):
        for name in files:
            os.utime(os.path.join(folder, name), (NOW - seconds, NOW - seconds))
        os.utime(folder, (NOW - seconds, NOW - seconds))


@pytest.fixture
def home(tmp_path: Path) -> Path:
    path = tmp_path / "home" / "me"
    path.mkdir(parents=True)
    return path


def run(home: Path, cap: int = 0, dry_run: bool = False) -> None:
    clean([home.parent.parent], cap, home, NOW, dry_run)


class TestCaches:
    @staticmethod
    def cache(path: Path) -> Path:
        for i in range(3):
            (path / f"0{i}").mkdir(parents=True)
        (path / "trim.txt").write_text("1")
        return path

    @staticmethod
    def entry(cache: Path, name: str, hours: float, size: int = 100) -> Path:
        path = cache / name
        path.write_bytes(b"x" * size)
        os.utime(path, (NOW - hours * HOUR, NOW - hours * HOUR))
        return path

    def test_cap(self, home: Path) -> None:
        """Should hold all caches under one cap, and delete the oldest entries first."""
        a, b = self.cache(home / "a" / "cache"), self.cache(home / ".cache" / "go")
        oldest = self.entry(a, "00/1-a", 30)
        old = self.entry(b, "01/2-d", 20)
        recent = self.entry(a, "02/3-a", 10)
        run(home, cap=150)
        assert [p.exists() for p in (oldest, old, recent)] == [False, False, True]

    def test_under_cap(self, home: Path) -> None:
        """Should keep an old entry when the caches fit the cap."""
        entry = self.entry(self.cache(home / "cache"), "00/1-a", 1000)
        run(home, cap=100)
        assert entry.exists()

    def test_recent(self, home: Path) -> None:
        """Should keep an entry that a running go command can read."""
        entry = self.entry(self.cache(home / "cache"), "00/1-a", 5)
        run(home)
        assert entry.exists()

    def test_program(self, home: Path) -> None:
        """Should delete a cached program with its folder."""
        cache = self.cache(home / "cache")
        (cache / "00" / "1-d").mkdir()
        (cache / "00" / "1-d" / "ginkgo").write_bytes(b"x")
        age(cache / "00" / "1-d", DAY)
        run(home)
        assert not (cache / "00" / "1-d").exists()
        assert (cache / "trim.txt").exists()

    def test_dry_run(self, home: Path, capsys: pytest.CaptureFixture[str]) -> None:
        """Should only print what it would free."""
        entry = self.entry(self.cache(home / "cache"), "00/1-a", 30, size=2**20)
        run(home, dry_run=True)
        assert entry.exists()
        assert "1 caches: 0.0 GB, would free 0.0 GB" in capsys.readouterr().out


class TestScratch:
    @pytest.mark.parametrize(("hours", "kept"), [(4, True), (6, False)])
    def test_age(self, home: Path, hours: int, kept: bool) -> None:
        """Should delete the scratch folder of a go command after 5 hours."""
        folder = home / "tmp" / "go-build123"
        (folder / "b001").mkdir(parents=True)
        age(folder, hours * HOUR)
        run(home)
        assert folder.exists() == kept

    def test_interrupted(self, home: Path) -> None:
        """Should finish a delete that was interrupted."""
        folder = home / "go-build123.deleting"
        folder.mkdir()
        age(folder, 0)
        run(home)
        assert not folder.exists()


class TestBases:
    @staticmethod
    def base(path: Path, workspace: Path, days: float) -> Path:
        (path / "execroot").mkdir(parents=True)
        (path / "DO_NOT_BUILD_HERE").write_text(str(workspace))
        age(path, days * DAY)
        return path

    @pytest.mark.parametrize(
        ("exists", "days", "kept"),
        [(True, 13, True), (True, 15, False), (False, 0.5, True), (False, 2, False)],
    )
    def test_age(self, home: Path, exists: bool, days: float, kept: bool) -> None:
        """Should delete an unused base, and sooner when its workspace is gone."""
        workspace = home / "synnax"
        if exists:
            workspace.mkdir()
        base = self.base(home.parent.parent / "b" / "abc", workspace, days)
        run(home)
        assert base.exists() == kept

    def test_used(self, home: Path) -> None:
        """Should keep a base whose command log is new."""
        base = self.base(home / "b", home / "gone", 30)
        (base / "command.log").write_text("")
        os.utime(base / "command.log", (NOW, NOW))
        run(home)
        assert base.exists()

    def test_link(self, home: Path) -> None:
        """Should not delete the source checkout that a base links to."""
        source = home / "synnax" / "main.go"
        source.parent.mkdir()
        source.write_text("package main")
        base = home / "b"
        link = base / "execroot" / "_main" / "driver"
        link.parent.mkdir(parents=True)
        if os.name == "nt":
            subprocess.run(
                ["cmd", "/c", "mklink", "/J", str(link), str(source.parent)], check=True
            )
        else:
            link.symlink_to(source.parent)
        (base / "DO_NOT_BUILD_HERE").write_text(str(source.parent))
        for path in (base / "DO_NOT_BUILD_HERE", link.parent, link.parents[1], base):
            os.utime(path, (NOW - 15 * DAY, NOW - 15 * DAY))
        run(home)
        assert not base.exists()
        assert source.read_text() == "package main"

    def test_read_only(self, home: Path) -> None:
        """Should delete the read-only outputs of Bazel."""
        base = self.base(home / "b", home / "gone", 2)
        output = base / "execroot" / "out"
        output.write_text("")
        output.chmod(0o444)
        output.parent.chmod(0o555)
        age(base, 2 * DAY)
        run(home)
        assert not base.exists()

    def test_other_user(self, home: Path) -> None:
        """Should leave the home and the output bases of another user alone."""
        other = home.parent / "other"
        bases = [
            self.base(home.parent.parent / "b" / "abc", other / "synnax", 100),
            self.base(other / "b", home / "gone", 100),
        ]
        run(home)
        assert all(base.exists() for base in bases)


class TestFind:
    def test_unreadable(self, home: Path) -> None:
        """Should go past a folder that the user may not read."""
        locked = home / "locked"
        locked.mkdir()
        folder = home / "go-build1"
        folder.mkdir()
        age(folder, DAY)
        locked.chmod(0)
        try:
            run(home)
        finally:
            locked.chmod(0o700)
        assert not folder.exists()


class TestMain:
    def test_folder_missing(self, tmp_path: Path) -> None:
        """Should fail when a folder to look in does not exist."""
        result = subprocess.run(
            [sys.executable, SCRIPT, tmp_path / "no", "--cap-gb", "1"],
            capture_output=True,
            text=True,
        )
        assert result.returncode == 1
        assert "is not a folder" in result.stderr

    def test_clean(self, tmp_path: Path) -> None:
        """Should clean the folders it is given."""
        folder = tmp_path / "go-build1"
        folder.mkdir()
        old = time.time() - DAY
        os.utime(folder, (old, old))
        subprocess.run([sys.executable, SCRIPT, tmp_path, "--cap-gb", "1"], check=True)
        assert not folder.exists()
