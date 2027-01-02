#  Copyright 2027 Synnax Labs, Inc.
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
import time
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path

import pytest

import clean_caches
from clean_caches import Found, clean, entry_keep, list_processes

SCRIPT = Path(__file__).resolve().parents[1] / "clean_caches.py"
HOUR = 3600
DAY = 24 * HOUR
NOW = 1_800_000_000.0


def link(path: Path, target: Path) -> None:
    """Links a path to a folder, as Bazel does on each system."""
    if os.name == "nt":
        command = ["cmd", "/c", "mklink", "/J", str(path), str(target)]
        subprocess.run(command, check=True)
    else:
        path.symlink_to(target)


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


@contextmanager
def locked(path: Path) -> Iterator[None]:
    """Takes all access to a folder away."""
    path.chmod(0)
    try:
        yield
    finally:
        path.chmod(0o700)


def run(home: Path, cap: int = 0, dry_run: bool = False) -> None:
    clean([home.parent.parent], cap, home, NOW, 6 * HOUR, dry_run)


class TestCaches:
    @staticmethod
    def cache(path: Path) -> Path:
        for name in ("00", "01", "02", "ff"):
            (path / name).mkdir(parents=True)
        (path / "README").write_text("This directory holds cached build artifacts")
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
        assert (cache / "README").exists()

    def test_dry_run(self, home: Path, capsys: pytest.CaptureFixture[str]) -> None:
        """Should only print what it would free."""
        entry = self.entry(self.cache(home / "cache"), "00/1-a", 30, size=2**20)
        run(home, dry_run=True)
        assert entry.exists()
        assert "1 caches: 0.0 GB, would free 0.0 GB" in capsys.readouterr().out

    def test_overlap(self, home: Path) -> None:
        """Should count a cache once when two of the folders hold it."""
        entry = self.entry(self.cache(home / "cache"), "00/1-a", 30)
        clean([home.parent, home], 150, home, NOW, 6 * HOUR, False)
        assert entry.exists()

    def test_other_folder(self, home: Path) -> None:
        """Should keep the files of a folder that only looks like a cache."""
        folder = home / "data"
        (folder / "00").mkdir(parents=True)
        (folder / "README").touch()
        entry = self.entry(folder, "00/1-a", 30)
        run(home)
        assert entry.exists()

    def test_other_file(self, home: Path) -> None:
        """Should delete only the names that Go gives its entries."""
        cache = self.cache(home / "cache")
        kept = [self.entry(cache, name, 30) for name in ("00/notes.txt", "README")]
        entry = self.entry(cache, "00/1-d", 30)
        run(home)
        assert all(path.exists() for path in kept)
        assert not entry.exists()

    def test_link(self, home: Path) -> None:
        """Should not delete what a link in a cache leads to."""
        source = home / "synnax" / "main.go"
        source.parent.mkdir()
        source.write_text("package main")
        cache = self.cache(home / "cache")
        link(cache / "00" / "1-d", source.parent)
        (cache / "ff").rmdir()
        link(cache / "ff", source.parent)
        # Windows cannot set the time of a link, so the links are old in the future.
        clean([home], 0, home, time.time() + DAY, 6 * HOUR, False)
        assert source.read_text() == "package main"

    def test_unreadable(self, home: Path) -> None:
        """Should trim the rest of a cache when it may not read a part."""
        cache = self.cache(home / "cache")
        entry = self.entry(cache, "00/1-a", 30)
        with locked(cache / "01"):
            run(home)
        assert not entry.exists()


class TestEntryKeep:
    @pytest.mark.parametrize(
        ("processes", "hours"),
        [
            ("   01:30 /bin/zsh\n", 1),
            ("   30:00 /usr/local/go/bin/go\n   10:00 go\n", 1.5),
            ("02:00:00 /x/core/custom-gcl\n", 3),
            ("3-04:00:00 go\n", 6),
            ("3-04:00:00 /usr/bin/gopls\n3-04:00:00 mongo\n", 1),
            (None, 6),
        ],
    )
    def test_keep(self, processes: str | None, hours: float) -> None:
        """Should keep entries for an hour more than the oldest go command is up."""
        assert entry_keep(processes) == hours * HOUR

    def test_no_ps(self, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should list nothing on a system without ps."""
        monkeypatch.setenv("PATH", "")
        assert list_processes() is None

    @pytest.mark.skipif(os.name == "nt", reason="Windows has no ps")
    def test_processes(self) -> None:
        """Should list the time up and the name of each process."""
        processes = list_processes()
        assert processes is not None
        for line in processes.splitlines():
            assert re.match(r"\s*(\d+-)?(\d+:)?\d+:\d+\s+\S", line), line


class TestScratch:
    @pytest.mark.parametrize(("hours", "kept"), [(4, True), (6, False)])
    def test_age(self, home: Path, hours: int, kept: bool) -> None:
        """Should delete the scratch folder of a go command after 5 hours."""
        folder = home / "tmp" / "go-build123"
        (folder / "b001").mkdir(parents=True)
        age(folder, hours * HOUR)
        run(home)
        assert folder.exists() == kept

    def test_used(self, home: Path) -> None:
        """Should keep a scratch folder when one of its folders is new."""
        folder = home / "go-build123"
        (folder / "b001").mkdir(parents=True)
        age(folder, DAY)
        os.utime(folder / "b001", (NOW, NOW))
        run(home)
        assert folder.exists()

    def test_interrupted(self, home: Path) -> None:
        """Should finish a delete that was interrupted."""
        folder = home / "go-build123.clean-caches-deleting"
        folder.mkdir()
        age(folder, 0)
        run(home)
        assert not folder.exists()

    def test_order(self, home: Path, capsys: pytest.CaptureFixture[str]) -> None:
        """Should trim the caches before it deletes a folder, which can be slow."""
        folder = home / "go-build1"
        folder.mkdir()
        age(folder, DAY)
        run(home)
        first, second = capsys.readouterr().out.splitlines()
        assert first.startswith("0 caches: ")
        assert second.startswith(f"deleted {folder}: ")

    @pytest.mark.parametrize("name", ["go-build", "go-build1.bak", "photos.deleting"])
    def test_other_name(self, home: Path, name: str) -> None:
        """Should keep a folder that no go command made."""
        folder = home / name
        folder.mkdir()
        age(folder, 30 * DAY)
        run(home)
        assert folder.exists()

    def test_stuck(self, home: Path, capsys: pytest.CaptureFixture[str]) -> None:
        """Should go on with the rest when it cannot delete a folder."""
        stuck = home / "go-build1.clean-caches-deleting"
        program = stuck / "b001" / "a.out"
        program.parent.mkdir(parents=True)
        program.touch()
        folder = home / "go-build2"
        folder.mkdir()
        age(folder, DAY)
        # Windows refuses to delete an open file, and the others look at the folder.
        with program.open(), locked(program.parent):
            run(home)
        assert f"could not delete {stuck}: " in capsys.readouterr().out
        assert not folder.exists()

    def test_ends(self, home: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should go past a go command that ends after the folders are listed."""
        ended, folder = home / "go-build1", home / "go-build2"
        folder.mkdir()
        age(folder, DAY)
        monkeypatch.setattr(
            clean_caches, "find", lambda *_: Found(scratch={ended, folder})
        )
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
        driver = base / "execroot" / "_main" / "driver"
        driver.parent.mkdir(parents=True)
        link(driver, source.parent)
        (base / "DO_NOT_BUILD_HERE").write_text(str(source.parent))
        for path in (base / "DO_NOT_BUILD_HERE", *driver.parents[:3]):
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

    def test_source(self, home: Path) -> None:
        """Should keep a source folder with a file that has the name of the marker."""
        source = home / "tools"
        source.mkdir()
        (source / "DO_NOT_BUILD_HERE").write_text("Build in ../synnax.")
        age(source, 100 * DAY)
        run(home)
        assert source.exists()

    @pytest.mark.parametrize("marker", [b"", b"synnax", b"/synnax/\xff"])
    def test_marker(
        self, home: Path, marker: bytes, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should keep a base when its marker does not tell whose it is."""
        base = self.base(home / "b", home / "gone", 100)
        (base / "DO_NOT_BUILD_HERE").write_bytes(marker)
        age(base, 100 * DAY)
        run(home)
        assert base.exists()
        assert f"kept {base}: its marker names no workspace" in capsys.readouterr().out

    def test_unreadable_workspace(self, home: Path) -> None:
        """Should not take a workspace that it may not read for one that is gone."""
        workspace = home / "locked" / "synnax"
        workspace.mkdir(parents=True)
        base = self.base(home / "b", workspace, 2)
        with locked(workspace.parent):
            run(home)
        assert base.exists()


class TestFind:
    @pytest.mark.parametrize("marker", [".git", ".gitignore"])
    def test_checkout(self, home: Path, marker: str) -> None:
        """Should not search a source checkout, which has thousands of folders."""
        folder = home / "synnax" / "go-build1"
        folder.mkdir(parents=True)
        (home / "synnax" / marker).write_text("")
        age(folder, DAY)
        run(home)
        assert folder.exists()

    @pytest.mark.parametrize("above", [0, 1])
    def test_home_checkout(self, home: Path, above: int) -> None:
        """Should search a home folder that its owner keeps in Git."""
        (home / ".git").mkdir()
        folder = home / "go-build1"
        folder.mkdir()
        age(folder, DAY)
        root = [home, home.parent][above]
        clean([root], 150, home, NOW, 6 * HOUR, False)
        assert not folder.exists()

    def test_unreadable(self, home: Path) -> None:
        """Should go past a folder that the user may not read."""
        private = home / "private"
        private.mkdir()
        folder = home / "go-build1"
        folder.mkdir()
        age(folder, DAY)
        with locked(private):
            run(home)
        assert not folder.exists()

    @pytest.mark.skipif(sys.platform != "darwin", reason="Only macOS asks")
    @pytest.mark.parametrize("name", ["Desktop", "Library/Photos"])
    def test_protected(self, home: Path, name: str) -> None:
        """Should not open a folder that macOS asks the user about."""
        folder, other = home / name / "go-build1", home / "Library/Caches/go-build1"
        for path in (folder, other):
            path.mkdir(parents=True)
            age(path, DAY)
        run(home)
        assert folder.exists()
        assert not other.exists()

    def test_windows_drive(self, home: Path) -> None:
        """Should leave the Windows drives alone in WSL."""
        folder = home.parent.parent / "mnt" / "c" / "Users" / "other" / "go-build1"
        folder.mkdir(parents=True)
        age(folder, DAY)
        run(home)
        assert folder.exists()


def start(home: Path, *args: str | Path) -> subprocess.CompletedProcess[str]:
    """Starts the script in the folder that holds a home."""
    return subprocess.run(
        [sys.executable, SCRIPT, *args, "--cap-gb", "1"],
        cwd=home.parent,
        env=os.environ | {"HOME": str(home), "USERPROFILE": str(home)},
        capture_output=True,
        text=True,
    )


class TestMain:
    def test_default_folders(self, tmp_path: Path) -> None:
        """Should look in the home folder and the temp folder by default."""
        folders = [tmp_path / name / "go-build1" for name in ("home/me", "temp")]
        old = time.time() - DAY
        for folder in folders:
            folder.mkdir(parents=True)
            os.utime(folder, (old, old))
        home, temp = (str(folder.parent) for folder in folders)
        names = {"HOME": home, "USERPROFILE": home, "TMPDIR": temp, "TEMP": temp}
        subprocess.run(
            [sys.executable, SCRIPT, "--cap-gb", "1"],
            env={**os.environ, **names},
            check=True,
        )
        assert not any(folder.exists() for folder in folders)

    def test_folder_missing(self, home: Path) -> None:
        """Should fail when a folder to look in does not exist."""
        result = start(home, home / "no")
        assert result.returncode == 1
        assert "is not a folder" in result.stderr

    def test_relative(self, home: Path) -> None:
        """Should know the home of another user below a relative folder."""
        folders = [home / "go-build1", home.parent / "other" / "go-build1"]
        old = time.time() - DAY
        for folder in folders:
            folder.mkdir(parents=True)
            os.utime(folder, (old, old))
        result = start(home, ".")
        assert result.returncode == 0, result.stderr
        assert [folder.exists() for folder in folders] == [False, True]

    def test_system_account(self, tmp_path: Path) -> None:
        """Should refuse an account whose home does not show where the others are."""
        result = start(Path(os.environ.get("SYSTEMROOT", "/root")), tmp_path)
        assert result.returncode == 1
        assert "not as a system account" in result.stderr
