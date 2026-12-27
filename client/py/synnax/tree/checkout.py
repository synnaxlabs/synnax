#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import subprocess
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path, PurePosixPath

from synnax.exceptions import ValidationError
from synnax.tree.errors import GitError
from x.fs import FilePath

FORMAT_FILE = "synnax.json"
"""The file at the root of every tree."""

PROJECTS_FOLDER = "projects"
PROJECT_FILE = "project.json"
_EXTENSIONS = {".json", ".arc"}


def is_tree_file(path: str) -> bool:
    """Returns whether the Core reads the file at path in a tree. It reads no hidden
    file, and no file of another kind, such as a README.
    """
    p = PurePosixPath(path)
    return p.suffix in _EXTENSIONS and not any(part.startswith(".") for part in p.parts)


def in_unit(path: str, unit: str) -> bool:
    """Returns whether the file at path in a tree is one of unit: the folder of a
    project, or an empty string for the records in no project.
    """
    if unit == "":
        return not path.startswith(f"{PROJECTS_FOLDER}/")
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
            root, unit = at.parent.parent, f"{PROJECTS_FOLDER}/{at.name}"
            if at.parent.name != PROJECTS_FOLDER or not (root / FORMAT_FILE).is_file():
                raise ValidationError(
                    f"{path} is not the root of a tree, which holds {FORMAT_FILE}, and "
                    f"not a folder in {PROJECTS_FOLDER} of one"
                )
        prefix, commit = (
            _git(root, "rev-parse", *args).decode().rstrip("\n")
            for args in (["--show-prefix"], ["--verify", "HEAD^{commit}"])
        )
        return cls(root=root, unit=unit, prefix=prefix, commit=commit)

    def check_clean(self) -> None:
        """Raises GitError when a file of the unit has changes that are in no commit."""
        spec = [f":(literal){self.unit}"]
        if self.unit == "":
            spec = [".", f":(exclude,literal){PROJECTS_FOLDER}"]
        out = _git(
            self.root,
            "status",
            "--porcelain=v1",
            "-z",
            "--no-renames",
            "--untracked-files=all",
            "--",
            *spec,
        )
        changed = [
            path
            for line in _split(out)
            if is_tree_file(path := line[3:].removeprefix(self.prefix))
        ]
        if len(changed) > 0:
            listed = "\n".join(f"  {path}" for path in changed)
            raise GitError(f"Commit or discard these changes first:\n{listed}")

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
            if kind == "blob" and mode != "120000" and is_tree_file(path):
                blobs[path] = blob
        blobs = {path: blob for path, blob in blobs.items() if keep(path)}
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
    return len(parts) == 3 and (parts[0], parts[2]) == (PROJECTS_FOLDER, PROJECT_FILE)


def _split(out: bytes) -> list[str]:
    """Returns the lines of out, each of which ends with a NUL."""
    return [line for line in out.decode(errors="surrogateescape").split("\0") if line]


def _start(
    root: Path, args: tuple[str, ...], input: bytes | None = None
) -> subprocess.CompletedProcess[bytes]:
    try:
        return subprocess.run(
            ["git", *args], cwd=root, input=input, capture_output=True, check=False
        )
    except FileNotFoundError as e:
        raise GitError("Cannot find the git command. Install Git first.") from e


def _succeeds(root: Path, *args: str) -> bool:
    return _start(root, args).returncode == 0


def _git(root: Path, *args: str, input: bytes | None = None) -> bytes:
    res = _start(root, args, input)
    if res.returncode != 0:
        reason = res.stderr.decode(errors="replace").strip()
        raise GitError(f"git {args[0]} failed in {root}: {reason}")
    return res.stdout
