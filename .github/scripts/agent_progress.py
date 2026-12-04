#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Tells a scheduled agent where the last run of its theme or area stopped.

Usage: agent_progress.py start [--previous <progress.json>] [--units <file>]
       [--root <dir>]

A progress file is the JSON object `{"done": [...], "not_reached": [...]}` that an agent
writes to AGENT_PROGRESS. Each entry is a path from the repository root. An entry
`<dir>/*` means the files directly in `<dir>`.

With `--units`, a file of one unit per line, `start` prints every unit: first the ones
the last run did not reach, then the ones it did not name, then the ones it did. This
rotates the units between runs. With no units, it prints the entries the last run did
not reach. Both drop an entry that no longer exists. A missing or bad progress file
counts as a first run.
"""

import argparse
import json
import sys
from dataclasses import dataclass, field
from pathlib import Path


@dataclass(frozen=True, kw_only=True)
class Progress:
    done: list[str] = field(default_factory=list)
    not_reached: list[str] = field(default_factory=list)


def _entries(value: object) -> list[str]:
    if not isinstance(value, list):
        return []
    return [e.strip() for e in value if isinstance(e, str) and e.strip()]


def load(path: Path | None) -> Progress:
    """Returns the progress in the file, or no progress when the file is missing or
    is not a progress object."""
    if path is None or not path.is_file():
        return Progress()
    try:
        raw = json.loads(path.read_text())
    except (json.JSONDecodeError, UnicodeDecodeError) as e:
        print(f"Ignoring the progress file {path}: {e}", file=sys.stderr)
        return Progress()
    if not isinstance(raw, dict):
        return Progress()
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


def start(progress: Progress, root: Path, units: list[str] | None = None) -> list[str]:
    """Returns the entries the run starts with, in order."""
    if units is None:
        return _unique([e for e in progress.not_reached if exists(root, e)])
    known = set(units)
    not_reached = [e for e in progress.not_reached if e in known]
    named = set(not_reached) | set(progress.done)
    new = [u for u in units if u not in named]
    done = [e for e in progress.done if e in known and e not in set(not_reached)]
    return _unique([*not_reached, *new, *done])


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    start_parser = commands.add_parser("start")
    start_parser.add_argument("--previous", type=Path)
    start_parser.add_argument("--units", type=Path)
    start_parser.add_argument("--root", type=Path, default=Path("."))
    args = parser.parse_args()
    units = None
    if args.units is not None:
        units = [u.strip() for u in args.units.read_text().splitlines() if u.strip()]
    for entry in start(load(args.previous), args.root, units):
        print(entry)


if __name__ == "__main__":
    main()
