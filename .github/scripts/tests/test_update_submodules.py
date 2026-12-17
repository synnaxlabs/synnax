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
from collections.abc import Callable
from pathlib import Path

import pytest

SCRIPT = Path(__file__).resolve().parents[1] / "update_submodules.sh"

# Isolates Git from the host's config, and allows file:// submodule URLs.
ENV = {
    **os.environ,
    "GIT_CONFIG_GLOBAL": os.devnull,
    "GIT_CONFIG_NOSYSTEM": "1",
    "GIT_CONFIG_COUNT": "1",
    "GIT_CONFIG_KEY_0": "protocol.file.allow",
    "GIT_CONFIG_VALUE_0": "always",
    "GIT_AUTHOR_NAME": "test",
    "GIT_AUTHOR_EMAIL": "test@synnaxlabs.com",
    "GIT_COMMITTER_NAME": "test",
    "GIT_COMMITTER_EMAIL": "test@synnaxlabs.com",
}


def git(cwd: Path, *args: str) -> str:
    return subprocess.run(
        ["git", *args], cwd=cwd, env=ENV, capture_output=True, text=True, check=True
    ).stdout.strip()


def repo(path: Path, file: str) -> Path:
    git(path.parent, "init", "-q", "-b", "main", path.name)
    commit(path, file)
    return path


def commit(path: Path, file: str) -> None:
    (path / file).write_text(file)
    git(path, "add", file)
    git(path, "commit", "-q", "-m", file)


def run(work: Path, *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [str(SCRIPT), *args], cwd=work, env=ENV, capture_output=True, text=True
    )


def update(work: Path) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["git", "submodule", "update", "--init", "--recursive"],
        cwd=work,
        env=ENV,
        capture_output=True,
        text=True,
    )


def gitdir(work: Path, path: str) -> Path:
    return Path(git(work / path, "rev-parse", "--absolute-git-dir"))


def empty_worktree(work: Path, path: str) -> None:
    for child in (work / path).iterdir():
        if child.name != ".git":
            child.unlink()


def kill_fetch(work: Path, path: str) -> None:
    """Leaves the submodule as a clone killed during its fetch: no objects, no refs, and
    a HEAD that names an unborn branch."""
    directory = gitdir(work, path)
    for entry in ("objects", "refs"):
        shutil.rmtree(directory / entry)
        (directory / entry).mkdir()
    (directory / "packed-refs").unlink(missing_ok=True)
    (directory / "HEAD").write_text("ref: refs/heads/main\n")
    empty_worktree(work, path)


def kill_clone_checkout(work: Path, path: str, *, locked: bool) -> None:
    """Leaves the submodule as a clone whose checkout was killed partway: HEAD on the
    fetched branch and part of the files. A hard kill also leaves the index under a
    stale index.lock; a kill that let Git clean up leaves no index."""
    git(work / path, "fetch", "-q", "origin", "+main:refs/heads/main")
    git(work / path, "symbolic-ref", "HEAD", "refs/heads/main")
    directory = gitdir(work, path)
    empty_worktree(work, path)
    (work / path / "plain.txt").write_text("partial")
    if locked:
        (directory / "index.lock").touch()
    else:
        (directory / "index").unlink()


def kill_move(work: Path, path: str) -> None:
    """Leaves the submodule as a move to the next recorded commit killed partway, after
    Git removed its lock: HEAD and index on the old commit, and some new files."""
    git(work / path, "fetch", "-q", "origin")
    target = git(work / path, "rev-parse", "origin/main")
    git(work, "update-index", "--cacheinfo", f"160000,{target},{path}")
    git(work, "commit", "-q", "-m", "move")
    (work / path / "later.txt").write_text("partial")


def journal(work: Path) -> Path:
    return Path(git(work, "rev-parse", "--absolute-git-dir")) / "unfinished-submodules"


def kill_delete(work: Path, path: str) -> None:
    """Leaves the submodule as a delete killed partway: the journal lists it, its
    worktree is gone, and its gitdir has lost HEAD."""
    directory = gitdir(work, path)
    journal(work).write_text(f"{work / path}\t{directory}\n")
    shutil.rmtree(work / path)
    (directory / "HEAD").unlink()


@pytest.fixture(scope="module")
def root(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """A superproject with two submodules, one of which nests a third. The plain
    submodule's main branch is a commit past the one the superproject records. Tests
    only read it."""
    path = tmp_path_factory.mktemp("upstream")
    leaf = repo(path / "leaf", "leaf.txt")
    outer = repo(path / "outer", "outer.txt")
    git(outer, "submodule", "add", "-q", str(leaf), "deps/leaf")
    git(outer, "commit", "-q", "-m", "leaf")
    plain = repo(path / "plain", "plain.txt")
    root = repo(path / "root", "root.txt")
    git(root, "submodule", "add", "-q", str(outer), "vendor/outer")
    git(root, "submodule", "add", "-q", str(plain), "vendor/plain")
    git(root, "commit", "-q", "-m", "submodules")
    commit(plain, "later.txt")
    return root


@pytest.fixture
def work(tmp_path: Path, root: Path) -> Path:
    """A clone of the superproject, with its submodules checked out by the script."""
    git(tmp_path, "clone", "-q", str(root), "work")
    work = tmp_path / "work"
    assert run(work).returncode == 0
    return work


class TestUpdateSubmodules:
    """Tests for checking out submodules in a reused workspace."""

    def test_should_check_out_every_submodule_in_a_fresh_clone(
        self, work: Path
    ) -> None:
        assert (work / "vendor/outer/outer.txt").read_text() == "outer.txt"
        assert (work / "vendor/outer/deps/leaf/leaf.txt").read_text() == "leaf.txt"
        assert (work / "vendor/plain/plain.txt").read_text() == "plain.txt"

    def test_should_clone_a_submodule_killed_during_its_fetch_again(
        self, work: Path
    ) -> None:
        recorded = git(work, "rev-parse", "HEAD:vendor/plain")
        kill_fetch(work, "vendor/plain")
        assert "Unable to find current revision" in update(work).stderr
        result = run(work)
        assert result.returncode == 0, result.stderr
        assert "::warning::Deleting unfinished submodule" in result.stdout
        assert git(work / "vendor/plain", "rev-parse", "HEAD") == recorded
        assert (work / "vendor/plain/plain.txt").read_text() == "plain.txt"

    def test_should_clone_a_submodule_with_a_stale_index_lock_again(
        self, work: Path
    ) -> None:
        recorded = git(work, "rev-parse", "HEAD:vendor/plain")
        kill_clone_checkout(work, "vendor/plain", locked=True)
        assert "index.lock': File exists" in update(work).stderr
        result = run(work)
        assert result.returncode == 0, result.stderr
        assert "::warning::Deleting unfinished submodule" in result.stdout
        assert git(work / "vendor/plain", "rev-parse", "HEAD") == recorded
        assert (work / "vendor/plain/plain.txt").read_text() == "plain.txt"

    @pytest.mark.parametrize(
        "kill",
        [
            lambda work, path: kill_clone_checkout(work, path, locked=False),
            kill_move,
        ],
        ids=["clone", "move"],
    )
    def test_should_finish_a_killed_checkout_in_place(
        self, work: Path, kill: Callable[[Path, str], None]
    ) -> None:
        kill(work, "vendor/plain")
        recorded = git(work, "rev-parse", "HEAD:vendor/plain")
        assert "would be overwritten" in update(work).stderr
        result = run(work)
        assert result.returncode == 0, result.stderr
        assert "::warning::" not in result.stdout
        assert git(work / "vendor/plain", "rev-parse", "HEAD") == recorded
        assert git(work / "vendor/plain", "status", "--porcelain") == ""

    def test_should_finish_the_deletes_of_a_cancelled_run(self, work: Path) -> None:
        recorded = git(work, "rev-parse", "HEAD:vendor/plain")
        kill_delete(work, "vendor/plain")
        assert "could not get a repository handle" in update(work).stderr
        result = run(work)
        assert result.returncode == 0, result.stderr
        assert "::warning::Deleting unfinished submodule" in result.stdout
        assert git(work / "vendor/plain", "rev-parse", "HEAD") == recorded
        assert not journal(work).exists()

    def test_should_clone_an_unfinished_nested_submodule_again(
        self, work: Path
    ) -> None:
        kill_fetch(work, "vendor/outer/deps/leaf")
        result = run(work)
        assert result.returncode == 0, result.stderr
        assert (work / "vendor/outer/deps/leaf/leaf.txt").read_text() == "leaf.txt"

    def test_should_keep_finished_submodules(self, work: Path) -> None:
        (work / "vendor/outer/untracked.txt").write_text("kept")
        kill_fetch(work, "vendor/plain")
        result = run(work)
        assert result.returncode == 0, result.stderr
        assert result.stdout.count("::warning::") == 1
        assert (work / "vendor/outer/untracked.txt").read_text() == "kept"

    def test_should_reset_only_set_up_submodules_with_initialized(
        self, work: Path
    ) -> None:
        recorded = git(work, "rev-parse", "HEAD:vendor/plain")
        git(work, "submodule", "deinit", "-q", "-f", "vendor/outer")
        git(work / "vendor/plain", "fetch", "-q", "origin")
        git(work / "vendor/plain", "checkout", "-q", "origin/main")
        assert git(work, "status", "--porcelain") == "M vendor/plain"
        result = run(work, "--initialized")
        assert result.returncode == 0, result.stderr
        assert git(work / "vendor/plain", "rev-parse", "HEAD") == recorded
        assert git(work, "status", "--porcelain") == ""
        assert not any((work / "vendor/outer").iterdir())
