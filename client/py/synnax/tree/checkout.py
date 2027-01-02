#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import os
import shutil
import subprocess
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path, PurePosixPath

from synnax.exceptions import ValidationError
from synnax.tree.errors import GitError
from x.fs import FilePath

FORMAT_FILE = "synnax.json"
"""The file at the root of every tree."""

_PROJECTS_FOLDER = "projects"
PROJECT_FILE = "project.json"
_EXTENSIONS = {".json", ".arc"}


def is_hidden(path: str) -> bool:
    """Returns whether path is a hidden file or folder, or in a hidden folder."""
    return any(part.startswith(".") for part in PurePosixPath(path).parts)


def is_tree_file(path: str) -> bool:
    """Returns whether the Core reads the file at path in a tree. It reads no hidden
    file, and no file of another kind, such as a README.
    """
    return PurePosixPath(path).suffix in _EXTENSIONS and not is_hidden(path)


def in_unit(path: str, unit: str) -> bool:
    """Returns whether the file at path in a tree is one of unit: the folder of a
    project, or an empty string for the records in no project.
    """
    if unit == "":
        return not path.startswith(f"{_PROJECTS_FOLDER}/")
    return path.startswith(f"{unit}/")


@dataclass(frozen=True)
class Checkout:
    """One unit of a tree in a Git checkout. A unit is one project, or the records in no
    project.

    Attributes:
        root: Is the folder that holds the tree.
        unit: Is the folder of the unit in the tree, such as ``"projects/stand 3"``, or
            an empty string for the records in no project.
        prefix: Is the path of the tree in the repository. It is empty, or ends with a
            slash.
        commit: Is the hash of the commit that is checked out.
    """

    root: Path
    unit: str
    prefix: str
    commit: str

    @classmethod
    def open(cls, path: FilePath) -> "Checkout":
        """Returns the unit at path: the root of a tree for the records in no project,
        or the folder of a project in a tree.

        :raises ValidationError: If path is neither of the two.
        :raises GitError: If path is in no Git repository, or in one with no commit.
        """
        at = Path(path).resolve()
        root, unit = at, ""
        if not (at / FORMAT_FILE).is_file():
            root, unit = at.parent.parent, f"{_PROJECTS_FOLDER}/{at.name}"
            if at.parent.name != _PROJECTS_FOLDER or not (root / FORMAT_FILE).is_file():
                raise ValidationError(
                    f"{path} is not the root of a tree, which holds {FORMAT_FILE}, and "
                    f"not a folder in {_PROJECTS_FOLDER} of one"
                )
        prefix = _prefix(root)
        if unit != "":
            # A disk that ignores case also finds the folder by another case than Git
            # has, and only Git tells the right one.
            inside = _prefix(at)
            unit = "/".join(inside.rstrip("/").split("/")[-2:])
            if inside != f"{prefix}{unit}/":
                raise GitError(f"{path} is in another Git repository than its tree")
        head = "HEAD^{commit}"
        if not _succeeds(root, "rev-parse", "--verify", "--quiet", head):
            raise GitError(f"{root} is in a repository with no commit. Commit first.")
        commit = _git(root, "rev-parse", "--verify", head).decode().rstrip("\n")
        return cls(root=root, unit=unit, prefix=prefix, commit=commit)

    def _spec(self) -> list[str]:
        """Returns the arguments that limit a git command to the files of the unit."""
        if self.unit == "":
            return ["--", ".", f":(exclude,literal){_PROJECTS_FOLDER}"]
        return ["--", f":(literal){self.unit}"]

    def check_clean(self) -> None:
        """Raises GitError when a file of the unit has changes that are in no commit."""
        out = _git(
            self.root,
            "status",
            "--porcelain=v1",
            "-z",
            "--no-renames",
            "--untracked-files=all",
            *self._spec(),
        )
        changed = [
            path
            for line in _split(out)
            if is_tree_file(path := line[3:].removeprefix(self.prefix))
        ]
        if len(changed) > 0:
            listed = "\n".join(f"  {path}" for path in changed)
            raise GitError(f"Commit or discard these changes first:\n{listed}")

    def ignored(self) -> list[str]:
        """Returns the files of the unit that Git ignores, by their paths from the root
        of the tree. A folder that Git ignores whole ends with a slash.
        """
        out = _git(
            self.root,
            "ls-files",
            "--others",
            "--ignored",
            "--exclude-standard",
            "--directory",
            "-z",
            *self._spec(),
        )
        # With --directory, Git takes no notice of the part that excludes a folder.
        return [path for path in _split(out) if in_unit(path, self.unit)]

    def read(
        self, commit: str, keep: Callable[[str], bool], folder: str = ""
    ) -> dict[str, bytes]:
        """Returns the files of the tree in folder at commit that keep accepts, by their
        paths from the root of the tree.
        """
        blobs: dict[str, str] = {}
        args = ["ls-tree", "-r", "-z", "--full-tree", commit]
        if self.prefix + folder != "":
            args += ["--", self.prefix + folder]
        for line in _split(_git(self.root, *args)):
            info, _, path = line.partition("\t")
            mode, kind, blob = info.split(" ")
            path = path.removeprefix(self.prefix)
            # A symbolic link is a blob with the path of its target.
            if (
                kind == "blob"
                and mode != "120000"
                and is_tree_file(path)
                and keep(path)
            ):
                blobs[path] = blob
        return dict(zip(blobs, self._contents(list(blobs.values())), strict=True))

    def _contents(self, blobs: list[str]) -> list[bytes]:
        if len(blobs) == 0:
            return []
        out = _git(self.root, "cat-file", "--batch", input="\n".join(blobs).encode())
        contents, at = [], 0
        for _ in blobs:
            header = out.index(b"\n", at)
            start = header + 1
            end = start + int(out[at:header].split(b" ")[2])
            contents.append(out[start:end])
            # A line break follows each blob.
            at = end + 1
        return contents

    def has(self, commit: str) -> bool:
        """Returns whether the checkout holds commit. A shallow one can lack it."""
        return _succeeds(self.root, "cat-file", "-e", f"{commit}^{{commit}}")

    def is_shallow(self) -> bool:
        """Returns whether the checkout lacks a part of the history."""
        out = _git(self.root, "rev-parse", "--is-shallow-repository")
        return out.strip() == b"true"

    def builds_on(self, commit: str) -> bool:
        """Returns whether commit is in the history of the commit that is checked
        out.
        """
        return _succeeds(self.root, "merge-base", "--is-ancestor", commit, self.commit)

    def is_published(self) -> bool | None:
        """Returns whether the commit is on the default branch of the remote origin, or
        None when the checkout does not know that branch.
        """
        branch = "refs/remotes/origin/HEAD"
        if not _succeeds(self.root, "rev-parse", "--verify", "--quiet", branch):
            return None
        return _succeeds(self.root, "merge-base", "--is-ancestor", self.commit, branch)


def project_names(files: dict[str, bytes]) -> dict[str, str]:
    """Returns the name of each project in files, the files of a tree, by its folder. It
    leaves out a project whose file holds no name.
    """
    names = {}
    for path, content in files.items():
        if not is_project_file(path):
            continue
        try:
            name = json.loads(content)["name"]
        except (ValueError, KeyError, TypeError):
            continue
        if isinstance(name, str):
            names[str(PurePosixPath(path).parent)] = name
    return names


def is_project_file(path: str) -> bool:
    """Returns whether the file at path in a tree holds a project."""
    parts = PurePosixPath(path).parts
    return len(parts) == 3 and (parts[0], parts[2]) == (_PROJECTS_FOLDER, PROJECT_FILE)


def _split(out: bytes) -> list[str]:
    """Returns the lines of out, each of which ends with a NUL."""
    return [line for line in out.decode(errors="surrogateescape").split("\0") if line]


def _prefix(folder: Path) -> str:
    """Returns the path of folder in its repository, which is empty or ends with a
    slash.
    """
    out = _git(folder, "rev-parse", "--show-prefix")
    return out.decode(errors="surrogateescape").rstrip("\n")


def _find_git() -> str:
    """Returns the path of the git command. Windows looks for a command in the current
    folder first, where a repository can hold a git.exe of its own, so this looks only
    in the folders of PATH.
    """
    for folder in filter(None, os.get_exec_path()):
        found = shutil.which(os.path.join(folder, "git"))
        if found is not None:
            return found
    raise GitError("Cannot find the git command. Install Git first.")


def _start(
    root: Path, args: tuple[str, ...], input: bytes | None = None
) -> subprocess.CompletedProcess[bytes]:
    return subprocess.run(
        [_find_git(), *args], cwd=root, input=input, capture_output=True, check=False
    )


def _succeeds(root: Path, *args: str) -> bool:
    return _start(root, args).returncode == 0


def _git(root: Path, *args: str, input: bytes | None = None) -> bytes:
    res = _start(root, args, input)
    if res.returncode != 0:
        reason = res.stderr.decode(errors="replace").strip()
        raise GitError(f"git {args[0]} failed in {root}: {reason}")
    return res.stdout
