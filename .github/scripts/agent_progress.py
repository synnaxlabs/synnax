#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Tells a scheduled agent where the runs of its theme or area stopped.

Usage: agent_progress.py fetch <artifact> <dir>
       agent_progress.py start [--previous <progress.json>] [--units <file>]
       [--root <dir>] [--flat]
       agent_progress.py merge --previous <progress.json> --current <progress.json>
       --out <progress.json> [--root <dir>]
       git diff --numstat --no-renames <base> HEAD | agent_progress.py packages

A progress file is the JSON object `{"done": [...], "not_reached": [...]}`. Each entry
is a path from the repository root. An entry `<dir>/*` means the files directly in
`<dir>`. An agent writes the progress of its run to AGENT_PROGRESS.

`fetch` downloads the newest artifact of that name from a run on `main` into the
directory. A missing artifact leaves no file. A failed call leaves no file and exits 1.

`merge` writes the progress to save after a run to `--out`: `not_reached` of the run,
and `done` of all runs, oldest first. A run that wrote no file leaves the earlier
progress, and with neither file, `merge` writes nothing.

With `--units`, a file of one unit per line, `start` prints every unit: first the ones
the last run did not reach, then the ones no run finished, then the ones runs finished,
oldest first. This rotates the units between runs. A unit may carry text after a tab,
which progress entries leave out. With no units, `start` prints the entries the last run
did not reach. Both drop an entry that no longer exists. A missing or bad progress file
counts as a first run.

`packages` prints the directories of the changed source files, most added lines first.
It skips generated files.
"""

import argparse
import json
import subprocess
import sys
from collections import Counter
from dataclasses import dataclass, field
from fnmatch import fnmatch
from pathlib import Path, PurePosixPath
from typing import Any

SOURCE = {".go", ".ts", ".tsx", ".py", ".cpp", ".h", ".astro", ".rs"}
GENERATED = ("*.gen.*", "*_gen.*", "*/versions/*")
# The most `done` entries a progress file keeps.
MAX_DONE = 5_000
_TIMEOUT = 20


@dataclass(frozen=True, kw_only=True)
class Progress:
    done: list[str] = field(default_factory=list)
    not_reached: list[str] = field(default_factory=list)


def _entries(value: object) -> list[str]:
    if not isinstance(value, list):
        return []
    return [e.strip() for e in value if isinstance(e, str) and e.strip()]


def load(path: Path | None) -> Progress | None:
    """Returns the progress in the file, or None when the file is missing or is not a
    progress object."""
    if path is None or not path.is_file():
        return None
    try:
        raw = json.loads(path.read_text())
    except (json.JSONDecodeError, UnicodeDecodeError) as e:
        print(f"Ignoring the progress file {path}: {e}", file=sys.stderr)
        return None
    if not isinstance(raw, dict):
        return None
    return Progress(
        done=_entries(raw.get("done")), not_reached=_entries(raw.get("not_reached"))
    )


def exists(root: Path, entry: str) -> bool:
    """Returns whether the entry names a path in the repository at root."""
    path = Path(entry.removesuffix("/*"))
    if path.is_absolute() or ".." in path.parts:
        return False
    target = root / path
    return target.is_dir() if entry.endswith("/*") else target.exists()


def _unique(entries: list[str]) -> list[str]:
    return list(dict.fromkeys(entries))


def latest_run(artifacts: list[dict[str, Any]]) -> int | None:
    """Returns the run of the first unexpired artifact from `main` in the list, which
    the API sorts newest first."""
    for a in artifacts:
        run = a.get("workflow_run") or {}
        if not a.get("expired") and run.get("head_branch") == "main":
            return int(run["id"])
    return None


def fetch(name: str, directory: Path, repo: str) -> bool:
    """Downloads the newest artifact of the name into the directory. Returns false when
    a call fails, and true when the download works or no artifact exists."""
    try:
        listed = subprocess.run(
            ["gh", "api", f"repos/{repo}/actions/artifacts?name={name}&per_page=20"],
            check=True,
            capture_output=True,
            text=True,
            timeout=_TIMEOUT,
        )
        run = latest_run(json.loads(listed.stdout)["artifacts"])
        if run is None:
            return True
        download = ["gh", "run", "download", str(run), "--repo", repo, "-n", name]
        subprocess.run(
            [*download, "--dir", str(directory)],
            check=True,
            capture_output=True,
            timeout=_TIMEOUT,
        )
    except (OSError, subprocess.SubprocessError, ValueError, KeyError, TypeError) as e:
        print(f"Could not fetch {name}: {e}", file=sys.stderr)
        return False
    return True


def merge(
    previous: Progress | None, current: Progress | None, root: Path
) -> Progress | None:
    """Returns the progress to save after a run, or None when there is none."""
    if current is None:
        return previous
    earlier = previous.done if previous else []
    named = set(current.done) | set(current.not_reached)
    done = _unique([*(e for e in earlier if e not in named), *current.done])
    done = [e for e in done if exists(root, e)][-MAX_DONE:]
    return Progress(done=done, not_reached=current.not_reached)


def _key(unit: str) -> str:
    return unit.split("\t", 1)[0]


def _unit_of(entry: str, keys: set[str], root: Path, flat: bool) -> str | None:
    """Returns the unit that holds the entry: the entry itself, or for a file, the
    unit of its directory. A file in a unit's subdirectory counts for the unit unless
    the units are flat. A directory counts only for itself."""
    for form in (entry, entry.rstrip("/"), entry.removesuffix("/*")):
        if form in keys:
            return form
    path = PurePosixPath(entry.removesuffix("/*").rstrip("/"))
    if entry.endswith(("/", "/*")) or (root / path).is_dir():
        return None
    for unit in (f"{path.parent}/*", str(path.parent)):
        if unit in keys:
            return unit
    if not flat:
        for parent in path.parents:
            if str(parent) in keys:
                return str(parent)
    return None


def start(
    progress: Progress | None,
    root: Path,
    units: list[str] | None = None,
    *,
    flat: bool = False,
) -> list[str]:
    """Returns the entries the run starts with, in order. Flat units hold only the
    files directly in them."""
    progress = progress or Progress()
    if units is None:
        return _unique([e for e in progress.not_reached if exists(root, e)])
    by_key = {_key(u): u for u in units}
    keys = set(by_key)

    def of(entries: list[str]) -> list[str]:
        return _unique([u for e in entries if (u := _unit_of(e, keys, root, flat))])

    not_reached = of(progress.not_reached)
    done = [u for u in of(progress.done) if u not in set(not_reached)]
    named = set(not_reached) | set(done)
    new = [k for k in by_key if k not in named]
    return [by_key[k] for k in [*not_reached, *new, *done]]


def _source(path: str) -> bool:
    return PurePosixPath(path).suffix in SOURCE and not any(
        fnmatch(path, g) for g in GENERATED
    )


def packages(numstat: str) -> list[str]:
    """Returns the directories of the changed source files in `git diff --numstat`
    output, most added lines first. A file at the root has no directory, so it is
    left out."""
    added: Counter[str] = Counter()
    for line in numstat.splitlines():
        parts = line.split("\t")
        if len(parts) != 3 or not parts[0].isdigit() or not _source(parts[2]):
            continue
        parent = str(PurePosixPath(parts[2]).parent)
        if parent != ".":
            added[parent] += int(parts[0])
    return [d for d, n in sorted(added.items(), key=lambda i: (-i[1], i[0])) if n > 0]


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    fetch_parser = commands.add_parser("fetch")
    fetch_parser.add_argument("artifact")
    fetch_parser.add_argument("dir", type=Path)
    fetch_parser.add_argument("--repo", default="synnaxlabs/synnax")
    start_parser = commands.add_parser("start")
    start_parser.add_argument("--previous", type=Path)
    start_parser.add_argument("--units", type=Path)
    start_parser.add_argument("--root", type=Path, default=Path("."))
    start_parser.add_argument("--flat", action="store_true")
    merge_parser = commands.add_parser("merge")
    merge_parser.add_argument("--previous", type=Path, required=True)
    merge_parser.add_argument("--current", type=Path, required=True)
    merge_parser.add_argument("--out", type=Path, required=True)
    merge_parser.add_argument("--root", type=Path, default=Path("."))
    commands.add_parser("packages")
    args = parser.parse_args()
    if args.command == "packages":
        for package in packages(sys.stdin.read()):
            print(package)
        return
    if args.command == "fetch":
        sys.exit(0 if fetch(args.artifact, args.dir, args.repo) else 1)
    if args.command == "merge":
        merged = merge(load(args.previous), load(args.current), args.root)
        if merged is not None:
            text = json.dumps({"done": merged.done, "not_reached": merged.not_reached})
            args.out.parent.mkdir(parents=True, exist_ok=True)
            partial = args.out.with_name(f"{args.out.name}.partial")
            partial.write_text(text)
            partial.replace(args.out)
        return
    units = None
    if args.units is not None:
        units = [u.strip() for u in args.units.read_text().splitlines() if u.strip()]
    for entry in start(load(args.previous), args.root, units, flat=args.flat):
        print(entry)


if __name__ == "__main__":
    main()
