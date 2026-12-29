#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints what one shard of the Go module in the current directory tests: one line per
whole suite, as its relative path, and one line per part of a suite, as its relative
path, a space, and the Ginkgo file filter of the part.

Each shard takes a run of suites in path order, so suites that import the same packages
share one build of them. The cuts between the runs make the slowest shard as fast as
they can. A shard takes as long as go_build_suites.py builds its suites, plus the run
time of each suite: the first suite builds alone, and the rest build `--jobs` at a
time. The times file maps each suite to its recorded build and run seconds. A suite
with no recorded time counts the median times of the suites that have one.

A suite that runs longer than a shard's even share of the module is cut into parts by
test file, and its files go, slowest first, to the shard that ends soonest. Each part
runs the specs with a node in one of its files (`--focus-file`), and one more part runs
the specs with a node in none of them (`--skip-file`), so a spec can run twice but
never zero times. The suite file is in no part: a node at its top level is a node of
every spec, so its part would run them all. The files file maps each split suite to
the run seconds of each of its files, under the file's name; the specs whose leaf is in
no file of the suite count under `*`. A file with no recorded time counts the median
time of the suite's files.

Usage: go_shard_suites.py --times FILE [--files FILE] [--prefix DIR] [--jobs N]
       <shard> <shards>
"""

from __future__ import annotations

import argparse
import json
import re
import statistics
import subprocess
import sys
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass, field
from itertools import accumulate
from pathlib import Path

# The relative path of each package that has tests, with the module root as a dot.
SUITE = (
    "{{if or .TestGoFiles .XTestGoFiles}}"
    ".{{slice .ImportPath (len .Module.Path)}}{{end}}"
)
# The key of the files file for the specs whose leaf is in no file of the suite.
REST = "*"
SEP = r"[/\\]"


@dataclass(frozen=True)
class Time:
    """The recorded seconds of one suite."""

    build: float
    run: float


@dataclass
class Shard:
    """What one shard tests, and how long it takes."""

    suites: list[str] = field(default_factory=list)
    parts: list[str] = field(default_factory=list)
    seconds: float = 0.0


Lister = Callable[[], list[str]]
FileLister = Callable[[str], list[str]]


def list_suites() -> list[str]:
    out = subprocess.run(
        ["go", "list", "-f", SUITE, "./..."],
        stdout=subprocess.PIPE,
        text=True,
        check=True,
    ).stdout
    return [line for line in out.splitlines() if line]


def list_files(suite: str) -> list[str]:
    """Returns the test files of a suite that can go to a part: every test file but
    the suite file."""
    return sorted(
        p.name
        for p in Path(suite).glob("*_test.go")
        if not p.name.endswith("_suite_test.go")
    )


def load(path: Path) -> dict[str, Time]:
    return {s: Time(b, r) for s, (b, r) in json.loads(path.read_text()).items()}


def load_files(path: Path | None) -> dict[str, dict[str, float]]:
    return json.loads(path.read_text()) if path else {}


def fill(suites: Sequence[str], times: Mapping[str, Time]) -> list[Time]:
    """Returns the time of each suite, with the median times for unrecorded suites."""
    if not times:
        return [Time(0.0, 1.0) for _ in suites]
    median = Time(
        statistics.median(t.build for t in times.values()),
        statistics.median(t.run for t in times.values()),
    )
    return [times.get(s, median) for s in suites]


def cost(times: Sequence[Time], jobs: int) -> float:
    """Returns the seconds that one shard takes to build and run times, in order."""
    if not times:
        return 0.0
    builds = sum(t.build for t in times)
    return times[0].build + (builds - times[0].build) / jobs + sum(t.run for t in times)


def split(times: Sequence[Time], shards: int, jobs: int) -> list[range]:
    """Cuts the suites into `shards` runs in order, so the slowest run is as fast as
    it can be. A run may be empty when there are fewer suites than shards."""
    n = len(times)
    build = list(accumulate((t.build for t in times), initial=0.0))
    run = list(accumulate((t.run for t in times), initial=0.0))

    def run_cost(i: int, j: int) -> float:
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
                slowest = max(best[k - 1][i], run_cost(i, j))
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


def file_seconds(
    files: Sequence[str], recorded: Mapping[str, float], run: float
) -> tuple[dict[str, float], float]:
    """Returns the run seconds of each file and of the specs in no file, scaled so
    that they add up to the run seconds of the suite."""
    known = [recorded[f] for f in files if f in recorded]
    median = statistics.median(known) if known else 1.0
    seconds = {f: recorded.get(f, median) for f in files}
    rest = recorded.get(REST, 0.0)
    total = sum(seconds.values()) + rest
    scale = run / total if total > 0 else 0.0
    return {f: s * scale for f, s in seconds.items()}, rest * scale


def pattern(prefix: str, suite: str, files: Sequence[str]) -> str:
    """Returns a Ginkgo file filter that matches the files of a suite. A separator
    matches a slash or a Windows backslash. Ginkgo reads a colon as the start of a line
    filter, so the pattern holds none."""
    parts = [*prefix.split("/"), *suite.removeprefix(".").split("/")]
    folder = "".join(f"{re.escape(p)}{SEP}" for p in parts if p)
    names = "|".join(re.escape(f) for f in files)
    out = f"(^|{SEP}){folder}({names})$"
    if ":" in out:
        raise ValueError(f"the file filter of {suite} holds a colon: {out}")
    return out


def plan(
    suites: Sequence[str],
    times: Sequence[Time],
    recorded: Mapping[str, Mapping[str, float]],
    shards: int,
    jobs: int,
    prefix: str,
    file_lister: FileLister,
) -> list[Shard]:
    """Returns what each shard tests. With no suite longer than a shard's share, the
    shards take runs of suites in path order. Otherwise the parts of the long suites
    go first, largest first, and each other suite then goes to the shard that ends
    soonest, so a slow test file shares its shard with as little as it can."""
    share = cost(times, jobs) / shards
    big = [
        i
        for i, t in enumerate(times)
        if shards > 1 and t.run > share and len(file_lister(suites[i])) > 1
    ]
    if not big:
        return [
            Shard(
                suites=[suites[i] for i in r], seconds=cost([times[i] for i in r], jobs)
            )
            for r in split(times, shards, jobs)
        ]
    out = [Shard() for _ in range(shards)]
    for i in sorted(big, key=lambda i: -times[i].run):
        suite, time = suites[i], times[i]
        files = file_lister(suite)
        seconds, rest = file_seconds(files, recorded.get(suite, {}), time.run)
        held: dict[int, list[str]] = {}
        for f in sorted(files, key=lambda f: (-seconds[f], f)):
            held[place(out, held, time.build, seconds[f])].append(f)
        last = place(out, held, time.build, rest)
        focus = {k: pattern(prefix, suite, sorted(fs)) for k, fs in held.items() if fs}
        skip = pattern(prefix, suite, files)
        check(prefix, suite, files, list(focus.values()), skip)
        for k, f in sorted(focus.items()):
            out[k].parts.append(f"{suite} --focus-file={f}")
        out[last].parts.append(f"{suite} --skip-file={skip}")
    whole = [i for i in range(len(suites)) if i not in big]
    for i in sorted(whole, key=lambda i: (-times[i].build - times[i].run, suites[i])):
        k = min(range(shards), key=lambda k: out[k].seconds)
        build = times[i].build if out[k].seconds == 0 else times[i].build / jobs
        out[k].seconds += build + times[i].run
        out[k].suites.append(suites[i])
    for shard in out:
        shard.suites.sort()
    return out


def place(
    shards: list[Shard], held: dict[int, list[str]], build: float, seconds: float
) -> int:
    """Gives seconds of a split suite to the shard that ends soonest, counting the
    build of the suite on a shard that does not hold it yet, and returns the shard."""
    k = min(
        range(len(shards)),
        key=lambda k: shards[k].seconds + (0 if k in held else build),
    )
    if k not in held:
        held[k] = []
        shards[k].seconds += build
    shards[k].seconds += seconds
    return k


def check(
    prefix: str, suite: str, files: Sequence[str], focus: Sequence[str], skip: str
) -> None:
    """Raises unless the path of each file, with slashes and with backslashes, matches
    exactly one focus filter and the skip filter, so no spec of a file falls between
    the parts."""
    folder = "/".join(p for p in (prefix, suite.removeprefix(".").strip("/")) if p)
    for f in files:
        posix = f"/w/{folder}/{f}"
        for path in (posix, "C:" + posix.replace("/", "\\")):
            hits = sum(bool(re.search(p, path)) for p in focus)
            skipped = bool(re.search(skip, path))
            if hits != 1 or not skipped:
                raise RuntimeError(
                    f"{suite}: {path} matches {hits} parts and "
                    f"{'the' if skipped else 'not the'} skip filter"
                )


def main(
    argv: Sequence[str] | None = None,
    lister: Lister = list_suites,
    file_lister: FileLister = list_files,
) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--times", type=Path, required=True)
    parser.add_argument("--files", type=Path)
    parser.add_argument("--prefix", default="")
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
    shards = plan(
        suites,
        times,
        load_files(args.files),
        args.shards,
        args.jobs,
        args.prefix,
        file_lister,
    )
    for k, s in enumerate(shards, 1):
        print(
            f"Shard {k}: {len(s.suites)} suites, {len(s.parts)} parts, "
            f"{s.seconds:.0f} s",
            file=sys.stderr,
        )
    for line in shards[args.shard - 1].suites + shards[args.shard - 1].parts:
        print(line)
    return 0


if __name__ == "__main__":
    sys.exit(main())
