#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Keeps build caches from filling the disk of a machine that many sessions share.

Each session puts its caches where it likes, so this finds them by the files that the
tools write into them:

- Go and golangci-lint caches: together they stay under `--cap-gb`. The entries used
  last stay, and so does each entry that an active go command can read. Go itself
  deletes only entries unused for 5 days, and has no size limit.
- Scratch folders of Go commands that were killed: deleted after 5 hours.
- Bazel output bases: deleted after 14 days without use, or after 1 day when their
  workspace is gone. Bazel never deletes one.

It leaves the home folders of other users alone, and the output bases of the workspaces
in them.

It looks in the home folder and the temp folder unless it gets other folders. On macOS,
it skips the folders that macOS asks the user about, such as Documents, and looks only
in Caches in a Library folder.

Usage: clean_caches.py [<folder>...] --cap-gb <size> [--dry-run]
"""

import argparse
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import time
from collections.abc import Callable, Iterable
from dataclasses import dataclass, field
from pathlib import Path

_HOUR = 3600
_DAY = 24 * _HOUR
_GB = 1024**3
# No go command takes longer than this.
_SCRATCH_KEEP = 5 * _HOUR
# gopls is not here: it stays up for days, and checks types from source.
_GO_COMMANDS = {"go", "golangci-lint", "custom-gcl"}
_BASE_KEEP = 14 * _DAY
_ORPHAN_KEEP = _DAY
# Deep enough for C:/Users/<user>/AppData/Local/Temp/go-build123.
_DEPTH = 6
_SKIP = {
    ".git",
    "$Recycle.Bin",
    # The Windows drives in WSL. Their home folders are not next to the one in WSL.
    "mnt",
    "node_modules",
    "Program Files",
    "Program Files (x86)",
    "ProgramData",
    "System Volume Information",
    "Windows",
}
if sys.platform == "darwin":
    # macOS asks the user before it opens these. A scheduled job then waits forever,
    # because nobody sees the question.
    _SKIP |= {"Desktop", "Documents", "Downloads", "Movies", "Music", "Pictures"}
_BASE_MARKER = "DO_NOT_BUILD_HERE"
_DELETING = ".clean-caches-deleting"


@dataclass
class Found:
    """The folders that the cleaner looks after."""

    caches: set[Path] = field(default_factory=set)
    scratch: set[Path] = field(default_factory=set)
    bases: set[Path] = field(default_factory=set)
    stopped: set[Path] = field(default_factory=set)
    """The folders that an earlier start did not delete in full."""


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
    except OSError:
        # Another process removed it, or this user may not read it.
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
        if path.suffix == _DELETING:
            found.stopped.add(path)
            continue
        if re.fullmatch(r"go-build\d+", path.name):
            found.scratch.add(path)
            continue
        names, folders = _list(path)
        # A person can also write a file with the name of the marker.
        if {_BASE_MARKER, "execroot"} <= names:
            found.bases.add(path)
        # The tools also write trim.txt, but only after their own cleanup ends once. They
        # make all 256 entry folders at once, and other folders with a README do not.
        elif {"README", "00", "ff"} <= names:
            found.caches.add(path)
        # A source checkout, or a copy of one, holds no cache, but thousands of folders.
        # A home folder can be one too, when its owner keeps the settings in Git.
        elif depth < _DEPTH and (
            not names & {".git", ".gitignore"} or depth == 0 or path == home
        ):
            # macOS also asks about many folders in Library, such as Photos.
            if sys.platform == "darwin" and path.name == "Library":
                folders = [p for p in folders if p.name == "Caches"]
            pending += [(p, depth + 1) for p in folders if p.name not in _SKIP]
    return found


def _idle(path: Path, cutoff: float) -> bool:
    """Returns whether nothing in a folder changed after the cutoff.

    Looks only at the top level, where each go command makes its folders and Bazel
    writes its command log. A scratch folder can hold thousands of folders. A folder
    that another process removes during the look, or that this user may not read, is in
    use.
    """
    try:
        if path.lstat().st_mtime > cutoff:
            return False
        with os.scandir(path) as entries:
            return all(
                e.stat(follow_symlinks=False).st_mtime <= cutoff for e in entries
            )
    except OSError:
        return False


def _workspace(base: Path) -> Path | None:
    """Returns the workspace of an output base, or None when its marker names none."""
    try:
        text = (base / _BASE_MARKER).read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        return None
    workspace = Path(text.strip())
    return workspace if workspace.is_absolute() else None


def _gone(path: Path) -> bool:
    """Returns whether a path does not exist. One that cannot be read can exist."""
    try:
        path.stat()
    except OSError as e:
        return isinstance(e, FileNotFoundError)
    return False


def entry_keep(processes: str | None) -> float:
    """Returns for how many seconds after its last use a cache entry must stay.

    A go command can read an entry until it ends, and Go marks a used entry at most once
    an hour. So the time is an hour more than the oldest go command is up.

    :param processes: The output of `ps -A -o etime= -o comm=`, or None when the system
        has no `ps`. Each go command can then be as old as the longest one.
    """
    if processes is None:
        return _SCRATCH_KEEP + _HOUR
    oldest = 0
    for line in processes.splitlines():
        elapsed, _, command = line.strip().partition(" ")
        if Path(command.strip()).name not in _GO_COMMANDS:
            continue
        # The format is [[days-]hours:]minutes:seconds.
        days, _, clock = elapsed.rpartition("-")
        seconds = 0
        for part in clock.split(":"):
            seconds = seconds * 60 + int(part)
        oldest = max(oldest, int(days or 0) * _DAY + seconds)
    return min(oldest, _SCRATCH_KEEP) + _HOUR


def list_processes() -> str | None:
    """Returns the time up and the name of each process, or None without `ps`."""
    # The ps of Git Bash on Windows has other options.
    if os.name == "nt" or shutil.which("ps") is None:
        return None
    # One -o for each field: macOS reads the text after the first = as a header.
    command = ["ps", "-A", "-o", "etime=", "-o", "comm="]
    return subprocess.run(command, check=True, capture_output=True, text=True).stdout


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


def trim(
    caches: Iterable[Path], cap: int, cutoff: float, dry_run: bool
) -> tuple[int, int]:
    """Deletes the entries used longest ago until the caches fit the cap together.

    Keeps the entries used after the cutoff. Returns the size before and the size
    deleted.
    """
    entries = []
    for cache in caches:
        for folder in _list(cache)[1]:
            if not re.fullmatch(r"[0-9a-f]{2}", folder.name):
                continue
            for name in _list(folder)[0]:
                # Go trims only these names too.
                if not re.fullmatch(r"[0-9a-f]+-[ad]", name):
                    continue
                path = os.path.join(folder, name)
                try:
                    entries.append((*_entry(path), path))
                except OSError:
                    continue
    total = sum(size for _, size, _ in entries)
    freed = 0
    for used, size, path in sorted(entries):
        if total - freed <= cap or used > cutoff:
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
                # Another process deleted it, so its space is free.
                pass
            except OSError:
                # Windows refuses to delete a file that a command reads.
                continue
        freed += size
    return total, freed


def _delete(path: Path, why: str, dry_run: bool) -> None:
    """Deletes a folder that nothing uses, or prints why it could not."""
    if dry_run:
        print(f"would delete {path}: {why}")
        return
    try:
        target = path
        if path.suffix != _DELETING:
            # Windows refuses to rename a folder in use, so it never loses only a part.
            target = path.rename(path.with_name(path.name + _DELETING))
        _remove(target)
    except OSError as e:
        print(f"could not delete {path}: {e}")
        return
    print(f"deleted {path}: {why}")


def clean(
    roots: list[Path], cap: int, home: Path, now: float, keep: float, dry_run: bool
) -> None:
    """Cleans the caches below the roots, and prints what it deletes."""
    found = find(roots, home)
    # The caches grow the fastest, and one output base can take an hour on a hard drive.
    total, freed = trim(found.caches, cap, now - keep, dry_run)
    print(
        f"{len(found.caches)} caches: {total / _GB:.1f} GB, "
        f"{'would free' if dry_run else 'freed'} {freed / _GB:.1f} GB",
        flush=True,
    )
    for path in sorted(found.stopped):
        _delete(path, "an earlier delete stopped", dry_run)
    for path in sorted(found.scratch):
        if _idle(path, now - _SCRATCH_KEEP):
            _delete(path, "left by a go command", dry_run)
    for path in sorted(found.bases):
        workspace = _workspace(path)
        if workspace is None:
            print(f"kept {path}: its marker names no workspace")
            continue
        if _foreign(workspace, home):
            continue
        orphan = _gone(workspace)
        if _idle(path, now - (_ORPHAN_KEEP if orphan else _BASE_KEEP)):
            why = "its workspace is gone" if orphan else "unused for 14 days"
            _delete(path, f"{why}, {workspace}", dry_run)


def main() -> None:
    parser = argparse.ArgumentParser(description="Limits the build caches.")
    parser.add_argument("folders", nargs="*", type=Path, help="where to look")
    parser.add_argument("--cap-gb", type=int, required=True, help="size of all caches")
    parser.add_argument("--dry-run", action="store_true", help="only print")
    args = parser.parse_args()
    folders = args.folders or [Path.home(), Path(tempfile.gettempdir())]
    for folder in folders:
        if not folder.is_dir():
            sys.exit(f"{folder} is not a folder")
    home = Path.home().resolve()
    # The home of a system account is not next to the home folders of the users.
    if home.is_relative_to(os.environ.get("SYSTEMROOT", "/root")):
        sys.exit("start it as a user, not as a system account")
    print(time.strftime("%Y-%m-%d %H:%M"))
    roots = [folder.resolve() for folder in folders]
    now, keep = time.time(), entry_keep(list_processes())
    clean(roots, args.cap_gb * _GB, home, now, keep, args.dry_run)


if __name__ == "__main__":
    main()
