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
        [--tail-budget PERCENT] [--min-time TIME] [--repetitions N] [--layouts N]
        [--identical] [--advisory]

Each directory holds the benchmark binaries of one build, at the same relative paths.
With --layouts N, each directory instead holds N links of its build, in subdirectories 0
to N - 1, each with its functions and data in a different order. Round r runs layout r
modulo N, so each round sees a different code layout, and a change that only moves code
does not make one build slower in every round. A binary with the same content in both
builds of layout 0 does not run, as the change cannot affect it, unless --identical is
set to measure the noise of the job. In each round, every other binary runs once per
build from a new copy, and the build that runs first alternates. Each run repeats each
case in a random order and takes the median, as the speed of a case depends on the cases
that ran before it. A latency case also reports the p50_ns, p99_ns and p100_ns counters
of x::bench::Latency, and each counter takes the same median, so P100 is the median of
the maxima of the repetitions. A case regresses when the median time or P50 of head is
more than budget percent over the median of base, or its P99 or P100 is more than tail
budget percent over, and every head value of that metric is over every base value. A
binary with a regressed case then runs the same number of rounds again, and each of its
cases is judged on all of its rounds. A binary that exits non-zero or reports a case
error stops running for that build. The script prints a Markdown table and appends it to
$GITHUB_STEP_SUMMARY when set. It exits 1 on a regression, unless advisory, or on a head
failure. A base failure is a warning.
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
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

NANOSECONDS = {"ns": 1.0, "us": 1e3, "ms": 1e6, "s": 1e9}


@dataclass
class Case:
    """The times of one benchmark case in nanoseconds, one per round and build. tails
    holds the P50, P99 and P100 of a latency case, keyed by metric."""

    base: list[float]
    head: list[float]
    tails: dict[str, "Case"] = field(default_factory=dict)


TAILS = ("p50", "p99", "p100")
"""The latency metrics, each read from the counter of the same name with an _ns
suffix."""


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


Stats = dict[str, float]
"""The metrics of one case in one run: its time, and its tails when it reports them."""


def times(report: dict[str, Any]) -> dict[str, Stats]:
    """Returns the median over the repetitions of each metric of each case in a Google
    Benchmark JSON report, in nanoseconds. Raises ValueError when a case reports an
    error."""
    found: dict[str, dict[str, list[float]]] = {}
    for run in report["benchmarks"]:
        if run.get("run_type") == "aggregate":
            continue
        if run.get("error_occurred"):
            raise ValueError(f"{run['name']}: {run.get('error_message', 'error')}")
        metrics = found.setdefault(run["name"], {})
        metrics.setdefault("time", []).append(
            run["real_time"] * NANOSECONDS[run["time_unit"]]
        )
        for metric in TAILS:
            if (value := run.get(f"{metric}_ns")) is not None:
                metrics.setdefault(metric, []).append(float(value))
    return {
        name: {metric: statistics.median(v) for metric, v in metrics.items()}
        for name, metrics in found.items()
    }


def run(binary: Path, min_time: str, repetitions: int) -> dict[str, Stats]:
    """Runs a new copy of one benchmark binary and returns the metrics of each of its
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


def layout(build: Path, layouts: int, r: int) -> Path:
    """Returns the directory of the binaries of build that round r runs."""
    return build / str(r % layouts) if layouts > 1 else build


def measure(
    base: Path,
    head: Path,
    names: list[str],
    rounds: int,
    min_time: str,
    repetitions: int,
    first: int = 0,
    layouts: int = 1,
) -> tuple[dict[Key, Case], dict[Key, str]]:
    """Runs the named binaries of both builds once per round from round first up to
    rounds, interleaved, each round on its layout. Returns the times of each case keyed
    by binary and case name, and the error of each failed binary keyed by build and
    binary."""
    cases: dict[Key, Case] = {}
    failures: dict[Key, str] = {}
    for r in range(first, rounds):
        builds = [
            ("base", layout(base, layouts, r)),
            ("head", layout(head, layouts, r)),
        ]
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
                for case, stats in found.items():
                    entry = cases.setdefault((name, case), Case([], []))
                    add(entry, build, stats)
    return cases, failures


def add(case: Case, build: str, stats: Stats) -> None:
    """Adds the metrics of one run of build to case."""
    getattr(case, build).append(stats["time"])
    for metric in TAILS:
        if metric in stats:
            tail = case.tails.setdefault(metric, Case([], []))
            getattr(tail, build).append(stats[metric])


def merge(into: Case, more: Case) -> None:
    """Adds the times of more to into."""
    into.base += more.base
    into.head += more.head
    for metric, tail in more.tails.items():
        merge(into.tails.setdefault(metric, Case([], [])), tail)


def change(case: Case) -> float:
    """Returns the change of the median head time over the median base time, in
    percent."""
    base = statistics.median(case.base)
    return (statistics.median(case.head) - base) / base * 100


def slower(case: Case, budget: float) -> bool:
    """Returns True when head is slower than base past the budget in percent, and
    every head value is over every base value."""
    if not case.base or not case.head:
        return False
    return change(case) > budget and min(case.head) > max(case.base)


def regressed(case: Case, budget: float, tail_budget: float) -> list[str]:
    """Returns the metrics of case that regressed: the time and P50 against budget, and
    P99 and P100 against tail_budget."""
    found = ["time"] if slower(case, budget) else []
    for metric, tail in sorted(case.tails.items(), key=lambda m: TAILS.index(m[0])):
        if slower(tail, budget if metric == "p50" else tail_budget):
            found.append(metric)
    return found


def regressions(
    cases: dict[Key, Case],
    failures: dict[Key, str],
    budget: float,
    tail_budget: float,
) -> list[Key]:
    """Returns the regressed cases of the binaries that did not fail."""
    failed = {binary for _, binary in failures}
    return sorted(
        k
        for k, c in cases.items()
        if k[0] not in failed and regressed(c, budget, tail_budget)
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
    tail_budget: float,
    layouts: int = 1,
) -> None:
    """Runs each binary with a regressed case for rounds more rounds, and adds the times
    to cases. A binary that fails in these rounds keeps its first verdict: a head
    failure goes to failures, and a base failure prints a warning."""
    suspects = sorted(
        {binary for binary, _ in regressions(cases, failures, budget, tail_budget)}
    )
    if not suspects:
        return
    more, more_failures = measure(
        base, head, suspects, 2 * rounds, min_time, repetitions, rounds, layouts
    )
    failed = {binary for _, binary in more_failures}
    for key, case in more.items():
        if key[0] in failed:
            continue
        merge(cases.setdefault(key, Case([], [])), case)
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


def tail_cell(case: Case, metric: str) -> str:
    """Returns the head value of one latency metric and its change over base."""
    tail = case.tails.get(metric)
    if tail is None or not tail.head:
        return "-"
    head = duration(statistics.median(tail.head))
    return f"{head} ({change(tail):+.1f}%)" if tail.base else head


def table(
    cases: dict[Key, Case],
    failures: dict[Key, str],
    unchanged: list[str],
    budget: float,
    tail_budget: float,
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
        tails = " | ".join(tail_cell(case, m) for m in TAILS)
        if binary in failed:
            status, rank = "failed", 0
        elif not case.base:
            status, rank = "new", 2
        elif not case.head:
            status, rank = "removed", 2
        elif metrics := regressed(case, budget, tail_budget):
            status, rank = f"regressed: {', '.join(metrics)}", 0
        else:
            status, rank = "ok", 1
        return rank, (
            f"| `{binary}` | `{name}` | {base} | {head} | {delta} | {tails} "
            f"| {status} |"
        )

    rows = sorted(row(k) for k in cases)
    return "\n".join(
        [
            f"Budget: {budget:g}% on the time and P50, {tail_budget:g}% on P99 and "
            "P100. Times are medians of real time per iteration. P100 is the median of "
            "the maxima of the repetitions.",
            "",
            "| Binary | Case | Base | Head | Change | P50 | P99 | P100 | Status |",
            "| --- | --- | --- | --- | ---: | ---: | ---: | ---: | --- |",
            *(line for _, line in rows),
            *(
                f"| `{binary}` | - | - | - | - | - | - | - | unchanged |"
                for binary in unchanged
            ),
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
    parser.add_argument("--tail-budget", type=float, default=25)
    parser.add_argument("--min-time", default="0.1s")
    parser.add_argument("--repetitions", type=int, default=3)
    parser.add_argument("--layouts", type=int, default=1)
    parser.add_argument("--identical", action="store_true")
    parser.add_argument("--advisory", action="store_true")
    args = parser.parse_args(argv)
    base, head = layout(args.base, args.layouts, 0), layout(args.head, args.layouts, 0)
    names = sorted(binaries(base) | binaries(head))
    unchanged = [] if args.identical else identical(base, head, names)
    for name in unchanged:
        print(f"Skipping {name}: the base and head binaries are identical", flush=True)
    names = [n for n in names if n not in unchanged]
    cases, failures = measure(
        args.base,
        args.head,
        names,
        args.rounds,
        args.min_time,
        args.repetitions,
        0,
        args.layouts,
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
        args.tail_budget,
        args.layouts,
    )
    report = table(cases, failures, unchanged, args.budget, args.tail_budget)
    print(report)
    if summary := os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(summary, "a") as f:
            f.write(f"## C++ benchmarks\n\n{report}\n")
    found = regressions(cases, failures, args.budget, args.tail_budget)
    level = "warning" if args.advisory else "error"
    for binary, case in found:
        metrics = ", ".join(
            regressed(cases[(binary, case)], args.budget, args.tail_budget)
        )
        print(
            f"::{level}::{binary} {case} regressed ({metrics}) past the "
            f"{args.budget:g}% budget or the {args.tail_budget:g}% tail budget"
        )
    for (build, binary), error in sorted(failures.items()):
        print(
            f"::{'error' if build == 'head' else 'warning'}::{build} {binary}: {error}"
        )
    head_failed = any(build == "head" for build, _ in failures)
    return 1 if head_failed or (found and not args.advisory) else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
