#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Runs the Google Benchmark binaries of two builds and fails on a regression.

    python3 compare_cpp_bench.py <base dir> <head dir> <rounds> <budget> <min time>

Each directory holds the benchmark binaries of one build, at the same relative paths. In
each round, every binary runs once per build, and the build that runs first alternates.
A case regresses when the median time of head is more than budget percent over the
median of base, and every head time is over every base time. The script prints a
Markdown table, appends it to $GITHUB_STEP_SUMMARY when set, and exits 1 on a
regression.
"""

import json
import os
import statistics
import subprocess
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Any

NANOSECONDS = {"ns": 1.0, "us": 1e3, "ms": 1e6, "s": 1e9}


@dataclass
class Case:
    """The times of one benchmark case in nanoseconds, one per round and build."""

    base: list[float]
    head: list[float]


def binaries(directory: Path) -> set[str]:
    """Returns the paths of the executables in directory, relative to it."""
    return {
        p.relative_to(directory).as_posix()
        for p in directory.rglob("*")
        if p.is_file() and os.access(p, os.X_OK)
    }


def times(report: dict[str, Any]) -> dict[str, float]:
    """Returns the real time in nanoseconds of each case in a Google Benchmark JSON
    report. Raises ValueError when a case reports an error."""
    found = {}
    for run in report["benchmarks"]:
        if run.get("run_type") == "aggregate":
            continue
        if run.get("error_occurred"):
            raise ValueError(f"{run['name']}: {run.get('error_message', 'error')}")
        found[run["name"]] = run["real_time"] * NANOSECONDS[run["time_unit"]]
    return found


def run(binary: Path, min_time: str) -> dict[str, float]:
    """Runs one benchmark binary and returns the time of each of its cases."""
    with tempfile.NamedTemporaryFile(suffix=".json") as out:
        subprocess.run(
            [
                str(binary),
                f"--benchmark_min_time={min_time}",
                f"--benchmark_out={out.name}",
                "--benchmark_out_format=json",
            ],
            check=True,
            stdout=subprocess.DEVNULL,
        )
        return times(json.loads(Path(out.name).read_text()))


def measure(
    base: Path, head: Path, rounds: int, min_time: str
) -> dict[tuple[str, str], Case]:
    """Runs every binary of both builds once per round, interleaved, and returns the
    times of each case keyed by binary and case name."""
    cases: dict[tuple[str, str], Case] = {}
    names = sorted(binaries(base) | binaries(head))
    for r in range(rounds):
        builds = [("base", base), ("head", head)]
        if r % 2:
            builds.reverse()
        for name in names:
            for build, directory in builds:
                if not (directory / name).exists():
                    continue
                print(f"Round {r + 1}/{rounds}: {build} {name}", flush=True)
                for case, t in run(directory / name, min_time).items():
                    entry = cases.setdefault((name, case), Case([], []))
                    getattr(entry, build).append(t)
    return cases


def change(case: Case) -> float:
    """Returns the change of the median head time over the median base time, in
    percent."""
    base = statistics.median(case.base)
    return (statistics.median(case.head) - base) / base * 100


def regressed(case: Case, budget: float) -> bool:
    """Returns True when head is slower than base past the budget in percent, and
    every head time is slower than every base time."""
    if not case.base or not case.head:
        return False
    return change(case) > budget and min(case.head) > max(case.base)


def duration(ns: float) -> str:
    """Formats a time in nanoseconds with the largest unit that keeps it over 1."""
    for unit, scale in (("s", 1e9), ("ms", 1e6), ("µs", 1e3)):
        if ns >= scale:
            return f"{ns / scale:.3g} {unit}"
    return f"{ns:.3g} ns"


def table(cases: dict[tuple[str, str], Case], budget: float) -> str:
    """Returns a Markdown table that compares each case, regressions first."""

    def row(key: tuple[str, str]) -> tuple[int, str]:
        case = cases[key]
        base = duration(statistics.median(case.base)) if case.base else "-"
        head = duration(statistics.median(case.head)) if case.head else "-"
        if not case.base:
            delta, status, rank = "-", "new", 2
        elif not case.head:
            delta, status, rank = "-", "removed", 2
        else:
            delta = f"{change(case):+.1f}%"
            status, rank = ("regressed", 0) if regressed(case, budget) else ("ok", 1)
        binary, name = key
        return rank, f"| `{binary}` | `{name}` | {base} | {head} | {delta} | {status} |"

    rows = sorted(row(k) for k in cases)
    return "\n".join(
        [
            f"Budget: {budget:g}%. Times are medians of real time per iteration.",
            "",
            "| Binary | Case | Base | Head | Change | Status |",
            "| --- | --- | --- | --- | ---: | --- |",
            *(line for _, line in rows),
        ]
    )


def main(base: str, head: str, rounds: str, budget: str, min_time: str) -> int:
    limit = float(budget)
    cases = measure(Path(base), Path(head), int(rounds), min_time)
    report = table(cases, limit)
    print(report)
    if summary := os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(summary, "a") as f:
            f.write(f"## C++ benchmarks\n\n{report}\n")
    failed = [k for k, c in cases.items() if regressed(c, limit)]
    for binary, case in failed:
        print(f"::error::{binary} {case} regressed past the {limit:g}% budget")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(*sys.argv[1:]))
