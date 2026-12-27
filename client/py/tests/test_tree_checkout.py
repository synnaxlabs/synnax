#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

import pytest

from synnax.exceptions import ValidationError
from synnax.tree import GitError
from synnax.tree.checkout import Checkout, in_unit, is_tree_file, project_names
from tests.git import commit, git, init, write

UNIT = "projects/stand [3]"
FILES = {
    "synnax.json": '{"format": 1}\n',
    "colors/colors.json": '{"type": "color"}\n',
    "projects/stand [3]/project.json": '{"name": "Stand 3"}\n',
    "projects/stand [3]/arc/interlock.arc": "x := 1\n",
    "projects/stand [3]/logs/events.json": '{"type": "log"}\n',
    "projects/stand 4/project.json": '{"name": "Stand 4"}\n',
}


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    """An empty Git repository."""
    return init(tmp_path / "repo")


@pytest.fixture(params=["", "infra/rig"])
def root(repo: Path, request: pytest.FixtureRequest) -> Path:
    """A committed tree at the root of a repository, and in a folder of one."""
    root: Path = repo / request.param
    write(root, FILES)
    commit(repo)
    return root


class TestCheckout:
    def test_open_project(self, root: Path) -> None:
        """Should open the folder of a project as the unit of that project."""
        unit = Checkout.open(root / UNIT)
        assert (unit.root, unit.unit) == (root, UNIT)
        assert unit.commit == git(root, "rev-parse", "HEAD")

    def test_open_root(self, root: Path) -> None:
        """Should open the root of a tree as the records in no project."""
        unit = Checkout.open(root)
        assert (unit.root, unit.unit) == (root, "")

    @pytest.mark.parametrize("path", ["projects", f"{UNIT}/logs", "colors", "nowhere"])
    def test_refuse_other_folder(self, root: Path, path: str) -> None:
        """Should refuse a folder that is not a unit of a tree."""
        with pytest.raises(ValidationError, match="is not the root of a tree"):
            Checkout.open(root / path)

    def test_refuse_no_repository(self, tmp_path: Path) -> None:
        """Should refuse a tree that no Git repository holds."""
        write(tmp_path, FILES)
        with pytest.raises(GitError, match="not a git repository"):
            Checkout.open(tmp_path)

    def test_refuse_no_commit(self, repo: Path) -> None:
        """Should refuse a repository with no commit."""
        write(repo, FILES)
        with pytest.raises(GitError, match="rev-parse"):
            Checkout.open(repo)

    def test_read_unit(self, root: Path) -> None:
        """Should read the files of a unit from the commit, not from the disk."""
        unit = Checkout.open(root / UNIT)
        write(root, {f"{UNIT}/arc/interlock.arc": "x := 1\r\n"})
        files = unit.read(unit.commit, lambda _: True, UNIT)
        assert files == {
            path: content.encode()
            for path, content in FILES.items()
            if in_unit(path, UNIT)
        }

    def test_read_older_commit(self, root: Path) -> None:
        """Should read the files that an older commit holds, in an older folder."""
        first = git(root, "rev-parse", "HEAD")
        git(root, "mv", UNIT, "projects/stand 3")
        write(root, {"projects/stand 3/logs/events.json": "{}\n"})
        commit(root)
        unit = Checkout.open(root / "projects" / "stand 3")
        old = unit.read(first, lambda _: True, UNIT)
        assert old[f"{UNIT}/logs/events.json"] == b'{"type": "log"}\n'
        assert unit.read(first, lambda _: True, "projects/stand 3") == {}

    def test_read_only_tree_files(self, root: Path) -> None:
        """Should leave out hidden files, files of other kinds, and symbolic links."""
        write(root, {"README.md": "# Rig", ".vscode/settings.json": "{}"})
        (root / "colors" / "link.json").symlink_to("colors.json")
        commit(root)
        unit = Checkout.open(root)
        assert set(unit.read(unit.commit, lambda _: True)) == set(FILES)

    @pytest.mark.parametrize(
        ("path", "at"),
        [
            (f"{UNIT}/logs/events.json", UNIT),
            (f"{UNIT}/logs/new.json", UNIT),
            ("colors/colors.json", ""),
        ],
    )
    def test_refuse_changes(self, root: Path, path: str, at: str) -> None:
        """Should refuse a unit with a changed or a new file, and name the file."""
        write(root, {path: "{}\n"})
        with pytest.raises(GitError) as exc:
            Checkout.open(root / at).check_clean()
        assert str(exc.value).endswith(f"\n  {path}")

    def test_refuse_deleted_file(self, root: Path) -> None:
        """Should refuse a unit with a deleted file."""
        (root / UNIT / "logs" / "events.json").unlink()
        with pytest.raises(GitError, match=r"events\.json"):
            Checkout.open(root / UNIT).check_clean()

    @pytest.mark.parametrize(
        ("path", "at"),
        [
            ("colors/colors.json", UNIT),
            ("projects/stand 4/project.json", UNIT),
            (f"{UNIT}/logs/events.json", ""),
            (f"{UNIT}/README.md", UNIT),
            (".vscode/settings.json", ""),
        ],
    )
    def test_accept_changes_elsewhere(self, root: Path, path: str, at: str) -> None:
        """Should accept a change of a file that is not in the unit."""
        write(root, {path: "{}\n"})
        Checkout.open(root / at).check_clean()

    def test_has(self, root: Path) -> None:
        """Should tell whether the checkout holds a commit."""
        unit = Checkout.open(root)
        assert unit.has(unit.commit)
        assert not unit.has("1" * 40)

    def test_is_published(self, repo: Path, tmp_path: Path) -> None:
        """Should tell whether the default branch of the remote has the commit."""
        write(repo, FILES)
        commit(repo)
        assert Checkout.open(repo).is_published() is None
        git(tmp_path, "clone", str(repo), "clone")
        clone = tmp_path / "clone"
        assert Checkout.open(clone).is_published() is True
        write(clone, {"colors/colors.json": "{}\n"})
        commit(clone)
        assert Checkout.open(clone).is_published() is False

    def test_no_git(self, root: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should say that the git command is missing."""
        monkeypatch.setenv("PATH", "")
        with pytest.raises(GitError, match="Install Git"):
            Checkout.open(root)


@pytest.mark.parametrize(
    ("path", "expected"),
    [
        ("logs/events.json", True),
        ("arc/interlock.arc", True),
        ("README.md", False),
        (".vscode/settings.json", False),
        ("logs/.hidden.json", False),
    ],
)
def test_is_tree_file(path: str, expected: bool) -> None:
    """Should accept the files that the Core reads in a tree."""
    assert is_tree_file(path) is expected


def test_project_names() -> None:
    """Should map the folder of each project to its name, and leave out a file with
    none.
    """
    assert project_names(
        {
            "projects/a/project.json": b'{"name": "Stand 3"}',
            "projects/b/project.json": b"{",
            "projects/c/project.json": b"[]",
            "projects/d/project.json": b'{"name": 3}',
            "projects/a/logs/project.json": b'{"name": "A log"}',
            "project.json": b'{"name": "No project"}',
        }
    ) == {"projects/a": "Stand 3"}
