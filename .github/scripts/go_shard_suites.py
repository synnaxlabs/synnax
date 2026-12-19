#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints the relative path of each test suite that one shard of the Go module in the
current directory runs.

Each shard takes a run of suites in path order, so suites that import the same packages
share one build of them. The cuts between the runs make the slowest shard as fast as
they can. A shard takes as long as go_build_suites.py builds its suites, plus the run
time of each suite: the first suite builds alone, and the rest build `--jobs` at a
time. The times file maps each suite to its recorded build and run seconds. A suite
with no recorded time counts the median times of the suites that have one.

Usage: go_shard_suites.py --times FILE [--jobs N] <shard> <shards>
"""

import argparse
import json
import statistics
import subprocess
import sys
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path

# The relative path of each package that has tests, with the module root as a dot.
SUITE = (
    "{{if or .TestGoFiles .XTestGoFiles}}"
    ".{{slice .ImportPath (len .Module.Path)}}{{end}}"
)


@dataclass(frozen=True)
class Time:
    """The recorded seconds of one suite."""

    build: float
    run: float


Lister = Callable[[], list[str]]


def list_suites() -> list[str]:
    out = subprocess.run(
        ["go", "list", "-f", SUITE, "./..."],
        stdout=subprocess.PIPE,
        text=True,
        check=True,
    ).stdout
    return [line for line in out.splitlines() if line]


def load(path: Path) -> dict[str, Time]:
    return {s: Time(b, r) for s, (b, r) in json.loads(path.read_text()).items()}


def fill(suites: Sequence[str], times: Mapping[str, Time]) -> list[Time]:
    """Returns the time of each suite, with the median times for unrecorded suites."""
    if not times:
        return [Time(0.0, 1.0) for _ in suites]
    median = Time(
        statistics.median(t.build for t in times.values()),
        statistics.median(t.run for t in times.values()),
    )
    return [times.get(s, median) for s in suites]


def split(times: Sequence[Time], shards: int, jobs: int) -> list[range]:
    """Cuts the suites into `shards` runs in order, so the slowest run is as fast as
    it can be. A run may be empty when there are fewer suites than shards."""
    n = len(times)
    build = [0.0]
    run = [0.0]
    for t in times:
        build.append(build[-1] + t.build)
        run.append(run[-1] + t.run)

    def cost(i: int, j: int) -> float:
        if i == j:
            return 0.0
        first = times[i].build
        return first + (build[j] - build[i] - first) / jobs + run[j] - run[i]

    # best[k][j] is the slowest of the first k runs when they hold suites 0 to j.
    best = [[0.0] + [float("inf")] * n]
    cuts: list[list[int]] = [[0] * (n + 1)]
    for k in range(1, shards + 1):
        row, cut = [float("inf")] * (n + 1), [0] * (n + 1)
        for j in range(n + 1):
            for i in range(j + 1):
                slowest = max(best[k - 1][i], cost(i, j))
                if slowest <= row[j]:
                    row[j], cut[j] = slowest, i
        best.append(row)
        cuts.append(cut)
    runs, j = [], n
    for k in range(shards, 0, -1):
        i = cuts[k][j]
        runs.append(range(i, j))
        j = i
    return runs[::-1]


def main(argv: Sequence[str] | None = None, lister: Lister = list_suites) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--times", type=Path, required=True)
    parser.add_argument("--jobs", type=int, default=2)
    parser.add_argument("shard", type=int)
    parser.add_argument("shards", type=int)
    args = parser.parse_args(argv)
    if not 1 <= args.shard <= args.shards:
        parser.error("shard must be from 1 to shards")
    if args.jobs < 1:
        parser.error("--jobs must be at least 1")
    suites = lister()
    times = fill(suites, load(args.times))
    runs = split(times, args.shards, args.jobs)
    for k, r in enumerate(runs, 1):
        print(f"Shard {k}: {len(r)} suites", file=sys.stderr)
    for i in runs[args.shard - 1]:
        print(suites[i])
    return 0


if __name__ == "__main__":
    sys.exit(main())
