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
       [--root <dir>] [--flat] [--slice-lines <n>]
       agent_progress.py merge --previous <progress.json> --current <progress.json>
       --out <progress.json> [--run <id>] [--root <dir>]
       git diff --numstat --no-renames <base> HEAD | agent_progress.py packages
       agent_progress.py slices [--max-lines <n>] [--root <dir>] <pathspec>...

A progress file is the JSON object `{"done": [...], "not_reached": [...]}`. Each entry
is a path from the repository root. An entry `<dir>/*` means the files directly in
`<dir>`. An agent writes the progress of its run to AGENT_PROGRESS.

`fetch` downloads the newest artifact of that name from a run on `main` into the
directory. A missing artifact leaves no file. A failed call leaves no file and exits 1.

`merge` writes the progress to save after a run to `--out`: `not_reached` of the run,
`done` of all runs, oldest first, and with `--run`, what the attempts of that run
finished. A run that wrote no file leaves the earlier
progress, and with neither file, `merge` writes nothing.

With `--units`, a file of one unit per line, `start` prints every unit: first the ones
the last run did not reach, then the ones no run finished, then the ones runs finished,
oldest first. This rotates the units between runs. A unit may carry text after a tab,
which progress entries leave out. With no units, `start` prints the entries the last run
did not reach. Both drop an entry that no longer exists. A missing or bad progress file
counts as a first run.

`packages` prints the directories of the changed source files, most added lines first.
It skips generated files.

`slices` splits the source files that git pathspecs match, less test files and
generated files, into units of at most `--max-lines` lines, and prints each with its
lines after a tab. A unit is a directory, `<dir>/*` for the files directly in a
directory over the limit, or one of those files when together they are over the limit
too. With `--slice-lines`, `start` reads these lines and prints an empty line after the
first units that hold that many lines: the slice the run reads first.
"""

import argparse
import json
import subprocess
import sys
from collections import Counter
from dataclasses import asdict, dataclass, field
from fnmatch import fnmatch
from pathlib import Path, PurePosixPath
from typing import Any

SOURCE = {".go", ".ts", ".tsx", ".py", ".cpp", ".h", ".astro", ".rs"}
GENERATED = (
    "*.gen.*",
    "*_gen.*",
    "*/versions/*",
    "*.pb.go",
    "*_pb2*.py",
    "*_string.go",
    "*_generated.*",
)
TESTS = (
    "*_test.*",
    "*.spec.*",
    "*/test_*.py",
    "*/mock/*",
    "*/testutil/*",
    "*/mock.h",
    "*/mock_api.h",
    "*/testutil.h",
)
# The most `done` entries a progress file keeps.
MAX_DONE = 5_000
_TIMEOUT = 20


@dataclass(frozen=True, kw_only=True)
class Progress:
    done: list[str] = field(default_factory=list)
    not_reached: list[str] = field(default_factory=list)
    # The workflow run that saved the progress, and what its attempts finished.
    run: str = ""
    run_done: list[str] = field(default_factory=list)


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
    run = raw.get("run")
    return Progress(
        done=_entries(raw.get("done")),
        not_reached=_entries(raw.get("not_reached")),
        run=run if isinstance(run, str) else "",
        run_done=_entries(raw.get("run_done")),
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
    previous: Progress | None, current: Progress | None, root: Path, run: str = ""
) -> Progress | None:
    """Returns the progress to save after an attempt of the run, or None when there
    is none. `run_done` gathers what the attempts of the run finished."""
    if current is None:
        return previous
    earlier = previous.done if previous else []
    named = set(current.done) | set(current.not_reached)
    done = _unique([*(e for e in earlier if e not in named), *current.done])
    done = [e for e in done if exists(root, e)][-MAX_DONE:]
    same = previous.run_done if previous and run and previous.run == run else []
    return Progress(
        done=done,
        not_reached=current.not_reached,
        run=run,
        run_done=_unique([*same, *current.done]),
    )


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


def cut(units: list[str], lines: int) -> int:
    """Returns how many of the units, each a path, a tab, and a line count, make the
    first slice: the fewest that hold the lines, and at least one."""
    held = 0
    for i, unit in enumerate(units):
        held += int(unit.split("\t")[1])
        if held >= lines:
            return i + 1
    return len(units)


def slices(lines: dict[str, int], max_lines: int) -> list[tuple[str, int]]:
    """Returns the units of the files, given as paths to their line counts, with the
    lines of each, in path order."""
    total: Counter[str] = Counter()
    files: dict[str, list[str]] = {}
    children: dict[str, set[str]] = {}
    for path, count in lines.items():
        parent = PurePosixPath(path).parent
        files.setdefault(str(parent), []).append(path)
        for d in (parent, *parent.parents):
            total[str(d)] += count
            if d != d.parent:
                children.setdefault(str(d.parent), set()).add(str(d))

    def split(d: str) -> list[tuple[str, int]]:
        if d != "." and total[d] <= max_lines:
            return [(d, total[d])]
        own = sorted(files.get(d, ()))
        held = sum(lines[f] for f in own)
        if held > max_lines:
            out = [(f, lines[f]) for f in own]
        else:
            out = [(f"{d}/*", held)] if own else []
        for child in sorted(children.get(d, ())):
            out += split(child)
        return out

    return split(".")


def _count_lines(root: Path, pathspecs: list[str]) -> dict[str, int]:
    listed = subprocess.run(
        ["git", "-C", str(root), "ls-files", "-z", "--", *pathspecs],
        check=True,
        capture_output=True,
    ).stdout.decode()
    lines = {}
    for path in filter(_source, listed.split("\0")):
        if any(fnmatch(path, t) for t in TESTS):
            continue
        with (root / path).open("rb") as f:
            lines[path] = sum(1 for _ in f)
    return lines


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
    start_parser.add_argument("--slice-lines", type=int)
    merge_parser = commands.add_parser("merge")
    merge_parser.add_argument("--previous", type=Path, required=True)
    merge_parser.add_argument("--current", type=Path, required=True)
    merge_parser.add_argument("--out", type=Path, required=True)
    merge_parser.add_argument("--run", default="")
    merge_parser.add_argument("--root", type=Path, default=Path("."))
    commands.add_parser("packages")
    slices_parser = commands.add_parser("slices")
    slices_parser.add_argument("--max-lines", type=int, default=5_000)
    slices_parser.add_argument("--root", type=Path, default=Path("."))
    slices_parser.add_argument("pathspecs", nargs="+")
    args = parser.parse_args()
    if args.command == "slices":
        counted = _count_lines(args.root, args.pathspecs)
        for unit, count in slices(counted, args.max_lines):
            print(f"{unit}\t{count}")
        return
    if args.command == "packages":
        for package in packages(sys.stdin.read()):
            print(package)
        return
    if args.command == "fetch":
        sys.exit(0 if fetch(args.artifact, args.dir, args.repo) else 1)
    if args.command == "merge":
        merged = merge(load(args.previous), load(args.current), args.root, args.run)
        if merged is not None:
            text = json.dumps(asdict(merged))
            args.out.parent.mkdir(parents=True, exist_ok=True)
            partial = args.out.with_name(f"{args.out.name}.partial")
            partial.write_text(text)
            partial.replace(args.out)
        return
    units = None
    if args.units is not None:
        units = [u.strip() for u in args.units.read_text().splitlines() if u.strip()]
    entries = start(load(args.previous), args.root, units, flat=args.flat)
    if args.slice_lines is not None and entries:
        entries.insert(cut(entries, args.slice_lines), "")
    for entry in entries:
        print(entry)


if __name__ == "__main__":
    main()
