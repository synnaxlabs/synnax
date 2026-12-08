#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Runs the Google Benchmark binaries of two builds and fails on a regression.

    python3 compare_cpp_bench.py <base dir> <head dir> [--rounds N] [--budget PERCENT]
        [--min-time TIME] [--repetitions N] [--advisory]

Each directory holds the benchmark binaries of one build, at the same relative paths. A
binary with the same content in both builds does not run, as the change cannot affect
it. In each round, every other binary runs once per build from a new copy, and the build
that runs first alternates. Each run repeats each case in a random order and takes the
median, as the speed of a case depends on the cases that ran before it. A case regresses
when the median time of head is more than budget percent over the median of base, and
every head time is over every base time. A binary with a regressed case then runs the
same number of rounds again, and each of its cases is judged on all of its rounds. A
binary that exits non-zero or reports a case error stops running for that build. The
script prints a Markdown table and appends it to $GITHUB_STEP_SUMMARY when set. It exits
1 on a regression, unless advisory, or on a head failure. A base failure is a warning.
"""

import argparse
import filecmp
import json
import os
import shutil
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


Key = tuple[str, str]
"""A build or binary path, then a binary path or case name."""


def binaries(directory: Path) -> set[str]:
    """Returns the paths of the executables in directory, relative to it."""
    return {
        p.relative_to(directory).as_posix()
        for p in directory.rglob("*")
        if p.is_file() and os.access(p, os.X_OK)
    }


def identical(base: Path, head: Path, names: list[str]) -> list[str]:
    """Returns the names of the binaries with the same content in base and head."""
    return [
        n
        for n in names
        if (base / n).is_file()
        and (head / n).is_file()
        and filecmp.cmp(base / n, head / n, shallow=False)
    ]


def times(report: dict[str, Any]) -> dict[str, float]:
    """Returns the median real time in nanoseconds of the repetitions of each case in a
    Google Benchmark JSON report. Raises ValueError when a case reports an error."""
    found: dict[str, list[float]] = {}
    for run in report["benchmarks"]:
        if run.get("run_type") == "aggregate":
            continue
        if run.get("error_occurred"):
            raise ValueError(f"{run['name']}: {run.get('error_message', 'error')}")
        found.setdefault(run["name"], []).append(
            run["real_time"] * NANOSECONDS[run["time_unit"]]
        )
    return {name: statistics.median(t) for name, t in found.items()}


def run(binary: Path, min_time: str, repetitions: int) -> dict[str, float]:
    """Runs a new copy of one benchmark binary and returns the time of each of its
    cases. Each file runs a few percent faster or slower than an identical copy in every
    run, so a copy per run keeps one file from biasing all the rounds of a build. The
    binary runs repetitions of its cases in a random order. A case can run about 10%
    slower after one sequence of cases than after another, and a fixed order gives the
    same sequence in every run of a build."""
    with tempfile.TemporaryDirectory() as directory:
        copy = Path(directory) / binary.name
        shutil.copy2(binary, copy)
        out = Path(directory) / "report.json"
        subprocess.run(
            [
                str(copy),
                f"--benchmark_min_time={min_time}",
                f"--benchmark_repetitions={repetitions}",
                "--benchmark_enable_random_interleaving=true",
                f"--benchmark_out={out}",
                "--benchmark_out_format=json",
            ],
            check=True,
            stdout=subprocess.DEVNULL,
        )
        return times(json.loads(out.read_text()))


def measure(
    base: Path,
    head: Path,
    names: list[str],
    rounds: int,
    min_time: str,
    repetitions: int,
    first: int = 0,
) -> tuple[dict[Key, Case], dict[Key, str]]:
    """Runs the named binaries of both builds once per round from round first up to
    rounds, interleaved. Returns the times of each case keyed by binary and case name,
    and the error of each failed binary keyed by build and binary."""
    cases: dict[Key, Case] = {}
    failures: dict[Key, str] = {}
    for r in range(first, rounds):
        builds = [("base", base), ("head", head)]
        if r % 2:
            builds.reverse()
        for name in names:
            for build, directory in builds:
                if not (directory / name).exists() or (build, name) in failures:
                    continue
                print(f"Round {r + 1}/{rounds}: {build} {name}", flush=True)
                try:
                    found = run(directory / name, min_time, repetitions)
                except (subprocess.CalledProcessError, ValueError) as e:
                    failures[(build, name)] = str(e)
                    continue
                for case, t in found.items():
                    entry = cases.setdefault((name, case), Case([], []))
                    getattr(entry, build).append(t)
    return cases, failures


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


def regressions(
    cases: dict[Key, Case], failures: dict[Key, str], budget: float
) -> list[Key]:
    """Returns the regressed cases of the binaries that did not fail."""
    failed = {binary for _, binary in failures}
    return sorted(
        k for k, c in cases.items() if k[0] not in failed and regressed(c, budget)
    )


def confirm(
    base: Path,
    head: Path,
    cases: dict[Key, Case],
    failures: dict[Key, str],
    rounds: int,
    min_time: str,
    repetitions: int,
    budget: float,
) -> None:
    """Runs each binary with a regressed case for rounds more rounds, and adds the times
    to cases. A binary that fails in these rounds keeps its first verdict: a head
    failure goes to failures, and a base failure prints a warning."""
    suspects = sorted({binary for binary, _ in regressions(cases, failures, budget)})
    if not suspects:
        return
    more, more_failures = measure(
        base, head, suspects, 2 * rounds, min_time, repetitions, rounds
    )
    failed = {binary for _, binary in more_failures}
    for key, case in more.items():
        if key[0] in failed:
            continue
        entry = cases.setdefault(key, Case([], []))
        entry.base += case.base
        entry.head += case.head
    for (build, binary), error in sorted(more_failures.items()):
        if build == "head":
            failures[(build, binary)] = error
        else:
            print(f"::warning::base {binary} failed to confirm: {error}")


def duration(ns: float) -> str:
    """Formats a time in nanoseconds to 3 digits, in the largest unit that keeps it at
    1 or over."""
    for unit, scale in (("s", 1e9), ("ms", 1e6), ("µs", 1e3)):
        if float(text := f"{ns / scale:.3g}") >= 1:
            return f"{text} {unit}"
    return f"{ns:.3g} ns"


def table(
    cases: dict[Key, Case],
    failures: dict[Key, str],
    unchanged: list[str],
    budget: float,
) -> str:
    """Returns a Markdown report that compares each case, regressions first, then the
    unchanged binaries, then lists the failed binaries."""
    failed = {binary for _, binary in failures}

    def row(key: Key) -> tuple[int, str]:
        case = cases[key]
        binary, name = key
        base = duration(statistics.median(case.base)) if case.base else "-"
        head = duration(statistics.median(case.head)) if case.head else "-"
        delta = f"{change(case):+.1f}%" if case.base and case.head else "-"
        if binary in failed:
            status, rank = "failed", 0
        elif not case.base:
            status, rank = "new", 2
        elif not case.head:
            status, rank = "removed", 2
        elif regressed(case, budget):
            status, rank = "regressed", 0
        else:
            status, rank = "ok", 1
        return rank, f"| `{binary}` | `{name}` | {base} | {head} | {delta} | {status} |"

    rows = sorted(row(k) for k in cases)
    return "\n".join(
        [
            f"Budget: {budget:g}%. Times are medians of real time per iteration.",
            "",
            "| Binary | Case | Base | Head | Change | Status |",
            "| --- | --- | --- | --- | ---: | --- |",
            *(line for _, line in rows),
            *(f"| `{binary}` | - | - | - | - | unchanged |" for binary in unchanged),
            *(
                f"\n{build} `{binary}` failed: {error}"
                for (build, binary), error in sorted(failures.items())
            ),
        ]
    )


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("base", type=Path)
    parser.add_argument("head", type=Path)
    parser.add_argument("--rounds", type=int, default=5)
    parser.add_argument("--budget", type=float, default=10)
    parser.add_argument("--min-time", default="0.1s")
    parser.add_argument("--repetitions", type=int, default=3)
    parser.add_argument("--advisory", action="store_true")
    args = parser.parse_args(argv)
    names = sorted(binaries(args.base) | binaries(args.head))
    unchanged = identical(args.base, args.head, names)
    for name in unchanged:
        print(f"Skipping {name}: the base and head binaries are identical", flush=True)
    names = [n for n in names if n not in unchanged]
    cases, failures = measure(
        args.base, args.head, names, args.rounds, args.min_time, args.repetitions
    )
    confirm(
        args.base,
        args.head,
        cases,
        failures,
        args.rounds,
        args.min_time,
        args.repetitions,
        args.budget,
    )
    report = table(cases, failures, unchanged, args.budget)
    print(report)
    if summary := os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(summary, "a") as f:
            f.write(f"## C++ benchmarks\n\n{report}\n")
    found = regressions(cases, failures, args.budget)
    level = "warning" if args.advisory else "error"
    for binary, case in found:
        print(f"::{level}::{binary} {case} regressed past the {args.budget:g}% budget")
    for (build, binary), error in sorted(failures.items()):
        print(
            f"::{'error' if build == 'head' else 'warning'}::{build} {binary}: {error}"
        )
    head_failed = any(build == "head" for build, _ in failures)
    return 1 if head_failed or (found and not args.advisory) else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
