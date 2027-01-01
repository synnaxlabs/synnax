#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Keeps build caches from filling the disk of a hardware test station.

Each session on a station puts its caches where it likes, so this finds them by the
files that the tools write into them:

- Go and golangci-lint caches: together they stay under `--cap-gb`. The entries used
  last stay. Go itself deletes only entries unused for 5 days, and has no size limit.
- Scratch folders of Go commands that were killed: deleted after 5 hours.
- Bazel output bases: deleted after 14 days without use, or after 1 day when their
  workspace is gone. Bazel never deletes one.

It leaves the home folders of other users alone, and the output bases of their
workspaces.

Usage: clean_caches.py <folder>... --cap-gb <size> [--dry-run]
"""

import argparse
import os
import re
import shutil
import stat
import sys
import time
from collections.abc import Callable
from dataclasses import dataclass, field
from pathlib import Path

_HOUR = 3600
_DAY = 24 * _HOUR
_GB = 1024**3
# Go marks a used entry at most once an hour, and a go command can read an entry until
# it ends. No go command on a station takes longer than this.
_ENTRY_KEEP = 6 * _HOUR
_SCRATCH_KEEP = 5 * _HOUR
_BASE_KEEP = 14 * _DAY
_ORPHAN_KEEP = _DAY
# Deep enough for C:/Users/<user>/AppData/Local/Temp/go-build123.
_DEPTH = 6
_SKIP = {
    ".git",
    "$Recycle.Bin",
    "node_modules",
    "Program Files",
    "Program Files (x86)",
    "ProgramData",
    "System Volume Information",
    "Windows",
}
_BASE_MARKER = "DO_NOT_BUILD_HERE"
_DELETING = ".deleting"


@dataclass
class Found:
    """The folders that the cleaner looks after."""

    caches: list[Path] = field(default_factory=list)
    scratch: list[Path] = field(default_factory=list)
    bases: list[Path] = field(default_factory=list)


def _list(path: Path) -> tuple[set[str], list[Path]]:
    """Returns the names in a folder, and the folders in it that are not links.

    A link can lead to a source checkout.
    """
    names, folders = set(), []
    try:
        with os.scandir(path) as entries:
            for entry in entries:
                names.add(entry.name)
                if entry.is_dir(follow_symlinks=False) and not entry.is_junction():
                    folders.append(Path(entry.path))
    except (FileNotFoundError, PermissionError):
        # Another process removed it, or it belongs to another user.
        pass
    return names, folders


def _foreign(path: Path, home: Path) -> bool:
    """Returns whether a path is in the home folder of another user."""
    return (
        path != home.parent
        and path.is_relative_to(home.parent)
        and not path.is_relative_to(home)
    )


def find(roots: list[Path], home: Path) -> Found:
    """Returns the caches, scratch folders, and output bases below the roots."""
    found = Found()
    pending = [(root, 0) for root in roots]
    while pending:
        path, depth = pending.pop()
        if _foreign(path, home):
            continue
        if re.fullmatch(r"go-build\d+", path.name) or path.suffix == _DELETING:
            found.scratch.append(path)
            continue
        names, folders = _list(path)
        if _BASE_MARKER in names:
            found.bases.append(path)
        elif {"trim.txt", "00"} <= names:
            found.caches.append(path)
        elif depth < _DEPTH:
            pending += [(p, depth + 1) for p in folders if p.name not in _SKIP]
    return found


def _last_use(path: Path) -> float:
    """Returns the newest change of a folder and the two levels below it."""
    newest = path.lstat().st_mtime
    for folder in (path, *_list(path)[1]):
        try:
            with os.scandir(folder) as entries:
                for entry in entries:
                    newest = max(newest, entry.stat(follow_symlinks=False).st_mtime)
        except (FileNotFoundError, PermissionError):
            continue
    return newest


def _remove(path: Path) -> None:
    """Deletes a folder without following its links."""

    def retry(function: Callable[..., object], name: str, error: BaseException) -> None:
        if isinstance(error, FileNotFoundError):
            return
        if function not in (os.unlink, os.rmdir):
            raise error
        # Bazel makes its outputs and their folders read-only. Windows looks at the
        # file itself, and the other systems look at its folder.
        target = name if os.name == "nt" else os.path.dirname(name)
        os.chmod(target, stat.S_IRWXU)
        function(name)

    # The prefix lets Windows delete a path of more than 260 characters.
    prefix = "\\\\?\\" if os.name == "nt" else ""
    shutil.rmtree(prefix + str(path.absolute()), onexc=retry)


def _entry(path: str) -> tuple[float, int]:
    """Returns the last use and the size of a cache entry.

    An entry is a file, or a folder that holds one program.
    """
    info = os.lstat(path)
    if not stat.S_ISDIR(info.st_mode):
        return info.st_mtime, info.st_size
    with os.scandir(path) as files:
        infos = [info, *(f.stat(follow_symlinks=False) for f in files)]
    return max(i.st_mtime for i in infos), sum(i.st_size for i in infos)


def trim(caches: list[Path], cap: int, now: float, dry_run: bool) -> tuple[int, int]:
    """Deletes the entries used longest ago until the caches fit the cap together.

    Returns the size before and the size deleted.
    """
    entries = []
    for cache in caches:
        for folder in _list(cache)[1]:
            if not re.fullmatch(r"[0-9a-f]{2}", folder.name):
                continue
            for name in os.listdir(folder):
                path = os.path.join(folder, name)
                try:
                    entries.append((*_entry(path), path))
                except FileNotFoundError:
                    continue
    total = sum(size for _, size, _ in entries)
    freed = 0
    for used, size, path in sorted(entries):
        if total - freed <= cap or used > now - _ENTRY_KEEP:
            break
        if not dry_run:
            try:
                # A go command that started since the scan can have used the entry.
                if _entry(path)[0] > used:
                    continue
                if os.path.isdir(path):
                    _remove(Path(path))
                else:
                    os.remove(path)
            except FileNotFoundError:
                continue
            except PermissionError:
                # Windows refuses to delete a file that a command reads.
                continue
        freed += size
    return total, freed


def _delete(path: Path, why: str, dry_run: bool) -> None:
    """Deletes a folder that nothing uses."""
    if not dry_run:
        # Windows refuses to rename a folder in use, so it never loses only a part.
        if path.suffix != _DELETING:
            try:
                path = path.rename(path.with_name(path.name + _DELETING))
            except PermissionError:
                print(f"kept {path}: in use")
                return
        _remove(path)
    print(f"{'would delete' if dry_run else 'deleted'} {path}: {why}")


def clean(roots: list[Path], cap: int, home: Path, now: float, dry_run: bool) -> None:
    """Cleans the caches below the roots, and prints what it deletes."""
    found = find(roots, home)
    for path in found.scratch:
        # A delete that was interrupted goes on.
        if path.suffix == _DELETING or _last_use(path) < now - _SCRATCH_KEEP:
            _delete(path, "left by a go command", dry_run)
    for path in found.bases:
        workspace = Path((path / _BASE_MARKER).read_text(encoding="utf-8").strip())
        if _foreign(workspace, home):
            continue
        orphan = not workspace.is_dir()
        if _last_use(path) < now - (_ORPHAN_KEEP if orphan else _BASE_KEEP):
            why = "its workspace is gone" if orphan else "unused for 14 days"
            _delete(path, f"{why}, {workspace}", dry_run)
    total, freed = trim(found.caches, cap, now, dry_run)
    print(
        f"{len(found.caches)} caches: {total / _GB:.1f} GB, "
        f"{'would free' if dry_run else 'freed'} {freed / _GB:.1f} GB"
    )


def main() -> None:
    parser = argparse.ArgumentParser(description="Limits the build caches.")
    parser.add_argument("folders", nargs="+", type=Path, help="where to look")
    parser.add_argument("--cap-gb", type=int, required=True, help="size of all caches")
    parser.add_argument("--dry-run", action="store_true", help="only print")
    args = parser.parse_args()
    for folder in args.folders:
        if not folder.is_dir():
            sys.exit(f"{folder} is not a folder")
    print(time.strftime("%Y-%m-%d %H:%M"))
    clean(args.folders, args.cap_gb * _GB, Path.home(), time.time(), args.dry_run)


if __name__ == "__main__":
    main()
