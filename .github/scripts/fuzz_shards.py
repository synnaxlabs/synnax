#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Splits the Go fuzz targets of the repo into shards that each finish in time.

`matrix` prints the jobs of the Go fuzz workflow as JSON. Each module with a fuzz target
gets as many shards as its targets need, so new targets add shards. `targets` prints the
targets of one shard, `<package> <target>` on each line. A shard is a contiguous block
of the sorted targets, which keeps the targets of a package together.

Usage: fuzz_shards.py matrix
       fuzz_shards.py targets <module> <shard> <shards>
"""

import json
import math
import re
import subprocess
import sys
from collections import defaultdict
from collections.abc import Iterable, Sequence
from pathlib import Path, PurePosixPath

ROOT = Path(__file__).resolve().parents[2]
SHARD_SECONDS = 30 * 60
"""The most time that the targets of a shard take, below the timeout of the step."""
BUILD_SECONDS = 10
"""The time to build and start one target, measured at up to 10 s in the Core."""
FUZZ_SECONDS = 60
MODULE_FUZZ_SECONDS = {"core": 20}
"""Core has more than ten times the targets of the other modules, so each gets less."""

Target = tuple[str, str]
MATCH = re.compile(r"^(?P<path>[^:]+):func (?P<name>Fuzz\w+)")


def group(matches: Iterable[str], modules: Iterable[str]) -> dict[str, list[Target]]:
    """Returns the sorted targets of each module, from the lines of a git grep."""
    roots = set(modules)
    targets: dict[str, set[Target]] = defaultdict(set)
    for line in matches:
        match = MATCH.match(line)
        if match is None:
            continue
        folder = PurePosixPath(match["path"]).parent
        root = next((p for p in (folder, *folder.parents) if str(p) in roots), None)
        if root is None:
            raise ValueError(f"{match['path']} is in no Go module")
        targets[str(root)].add((f"./{folder.relative_to(root)}", match["name"]))
    return {module: sorted(targets[module]) for module in sorted(targets)}


def fuzz_seconds(module: str) -> int:
    return MODULE_FUZZ_SECONDS.get(module, FUZZ_SECONDS)


def shard_count(module: str, targets: int) -> int:
    per_shard = SHARD_SECONDS // (fuzz_seconds(module) + BUILD_SECONDS)
    return math.ceil(targets / per_shard)


def matrix(targets: dict[str, list[Target]]) -> list[dict[str, str | int]]:
    rows: list[dict[str, str | int]] = []
    for module, found in targets.items():
        shards = shard_count(module, len(found))
        rows.extend(
            {
                "module": module,
                "artifact": module.replace("/", "-"),
                "shard": shard,
                "shards": shards,
                "fuzztime": f"{fuzz_seconds(module)}s",
            }
            for shard in range(1, shards + 1)
        )
    return rows


def block(targets: Sequence[Target], shard: int, shards: int) -> Sequence[Target]:
    """Returns the targets of a shard, which counts from 1."""
    size = len(targets)
    return targets[(shard - 1) * size // shards : shard * size // shards]


def git(*args: str) -> list[str]:
    done = subprocess.run(
        ["git", *args], cwd=ROOT, check=True, stdout=subprocess.PIPE, text=True
    )
    return done.stdout.splitlines()


def find() -> dict[str, list[Target]]:
    modules = [
        str(PurePosixPath(path).parent)
        for path in git("ls-files", "go.mod", "*/go.mod")
    ]
    return group(git("grep", "-E", "^func Fuzz", "--", "*_test.go"), modules)


def main(args: Sequence[str]) -> None:
    match args:
        case ["matrix"]:
            print(json.dumps(matrix(find())))
        case ["targets", module, shard, shards]:
            for package, name in block(find()[module], int(shard), int(shards)):
                print(package, name)
        case _:
            sys.exit(__doc__)


if __name__ == "__main__":
    main(sys.argv[1:])
