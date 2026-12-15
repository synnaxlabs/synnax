#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Runs the Go benchmarks of two checkouts and fails on a regression.

    python3 compare_go_bench.py <base dir> <head dir> <out dir> --manifest FILE
        [--rounds N] [--benchtime T] [--seed S] [--only FILE] [--flagged FILE]
        [--advisory]

The manifest lists the module, package, and -bench pattern of each benchmarked package.
In each round, the script links a test binary of each package in each checkout with a
new random function layout, and runs each binary once with -count 1. It builds with
-trimpath, so the two checkouts share the build cache, and the same source with the same
layout gives the same binary. A package whose first two binaries are the same can not
change, and the script skips it, after it checks that its -bench pattern matches a
benchmark. The checkout that runs first alternates. A change of code moves the functions
of a binary, and that alone can change a time by 5%. A new layout in each round makes
that effect part of the noise that the test measures, so it does not show as a
regression. The output of each package and checkout goes to <out dir>, and benchstat
compares the two. A benchmark regresses when a median grows with p < 0.05: a rise in
allocations of more than 0.5%, or a rise in time or bytes per operation of more than 2%
and more than 20 ns or 16 B. --flagged writes the regressed benchmarks to a file, and
the script then exits 0, so that a new job can run them again with --only. Without
--flagged, the script exits 1 on a regression, unless advisory. It exits 1 when a head
binary fails to build or run, or measures no benchmark of a package. A base that fails
is a warning, and its benchmarks show as new.
"""

import argparse
import csv
import filecmp
import io
import json
import os
import random
import re
import subprocess
import sys
from dataclasses import dataclass
from pathlib import Path

ALPHA = 0.05
"""The p-value under which benchstat calls a change significant."""

FLOORS = {"sec/op": (2.0, 20e-9), "B/op": (2.0, 16.0), "allocs/op": (0.5, 0.0)}
"""The percent and the absolute size that a change of each unit must both pass. Go
scheduling moves the allocations of rows of thousands by up to 0.25% of the median, and
almost never moves a small row, so allocations have no absolute floor: one more
allocation on a small row flags."""

UNITS = ("sec/op", "B/op", "allocs/op")
PROCS = re.compile(r"-\d+$")


@dataclass
class Package:
    """One benchmarked package of the manifest."""

    module: str
    package: str
    bench: str

    @property
    def id(self) -> str:
        """Returns a file name that names the package."""
        return re.sub(r"[^\w]+", "_", f"{self.module}/{self.package}").strip("_")


@dataclass
class Measure:
    """The medians of one unit of one benchmark in each checkout, and the p-value."""

    base: float | None
    head: float | None
    p: float


def regressed(unit: str, m: Measure) -> bool:
    """Returns True when the head measure regresses past the gate of its unit."""
    if m.base is None or m.head is None:
        return False
    percent, size = FLOORS[unit]
    delta = m.head - m.base
    return m.p < ALPHA and delta > size and delta > m.base * percent / 100


def parse(text: str) -> dict[str, dict[str, Measure]]:
    """Returns the measures of each benchmark in a benchstat CSV report of a base and a
    head file, or of a head file alone, keyed by name without the GOMAXPROCS suffix,
    then by unit. A benchmark that one file lacks has no measure for it."""
    found: dict[str, dict[str, Measure]] = {}
    unit, pair = "", False
    for row in csv.reader(io.StringIO(text)):
        if len(row) < 2 or row[0] == "geomean":
            continue
        if row[0] == "":
            if row[1] in UNITS:
                unit = row[1]
            else:
                unit, pair = "", len(row) > 3
            continue
        if not unit:
            continue
        cells = row + [""] * 7
        base, head = (cells[1], cells[3]) if pair else ("", cells[1])
        p = re.search(r"p=([\d.]+)", cells[6])
        found.setdefault(PROCS.sub("", row[0]), {})[unit] = Measure(
            float(base) if base else None,
            float(head) if head else None,
            float(p.group(1)) if p else 1.0,
        )
    return found


def pattern(name: str) -> str:
    """Returns a -bench pattern that matches only the benchmark with the given name, as
    benchstat prints it."""
    return "/".join(f"^{re.escape(part)}$" for part in f"Benchmark{name}".split("/"))


def build(root: Path, pkg: Package, binary: Path, seed: int) -> str | None:
    """Builds the test binary of pkg in the checkout at root, with the function layout
    of seed. Returns the error."""
    binary.parent.mkdir(parents=True, exist_ok=True)
    binary.unlink(missing_ok=True)
    result = subprocess.run(
        [
            "go",
            "test",
            "-c",
            "-trimpath",
            "-o",
            str(binary),
            f"-ldflags=-randlayout={seed}",
            pkg.package,
        ],
        cwd=root / pkg.module,
        capture_output=True,
        text=True,
    )
    if result.returncode != 0:
        return result.stderr.strip() or "go test -c failed"
    if not binary.exists():
        return "the package has no test files"
    return None


def lists(binary: Path, cwd: Path, bench: str) -> bool:
    """Returns True when binary has a benchmark whose top-level name matches the first
    part of the -bench pattern bench."""
    result = subprocess.run(
        [str(binary), f"-test.list={bench.split('/')[0]}"],
        cwd=cwd,
        capture_output=True,
        text=True,
    )
    return any(line.startswith("Benchmark") for line in result.stdout.splitlines())


def run(binary: Path, cwd: Path, bench: str, benchtime: str, out: Path) -> str | None:
    """Runs one benchmark binary once and appends its output to out. Returns the
    error."""
    result = subprocess.run(
        [
            str(binary),
            "-test.run=^$",
            f"-test.bench={bench}",
            "-test.benchmem",
            "-test.count=1",
            f"-test.benchtime={benchtime}",
        ],
        cwd=cwd,
        capture_output=True,
        text=True,
    )
    out.parent.mkdir(parents=True, exist_ok=True)
    with out.open("a") as f:
        f.write(result.stdout)
    if result.returncode != 0:
        return (result.stdout + result.stderr).strip()[-2000:]
    return None


def measure(
    roots: dict[str, Path],
    out: Path,
    packages: list[Package],
    only: dict[str, list[str]] | None,
    rounds: int,
    benchtime: str,
    seed: int,
) -> tuple[dict[tuple[str, str], str], list[Package]]:
    """Builds and runs the packages of both checkouts, interleaved, with the layout seed
    + r in round r. Skips each package whose two binaries of round 1 are the same.
    Returns the error of each failed binary keyed by checkout and package id, and the
    skipped packages."""
    failures: dict[tuple[str, str], str] = {}
    for build_name, root in roots.items():
        for pkg in packages:
            binary = out / "bin" / build_name / f"{pkg.id}.test"
            if err := build(root, pkg, binary, seed):
                failures[(build_name, pkg.id)] = err
    bins = out / "bin"
    skipped = [
        pkg
        for pkg in packages
        if not any((b, pkg.id) in failures for b in roots)
        and filecmp.cmp(
            bins / "base" / f"{pkg.id}.test",
            bins / "head" / f"{pkg.id}.test",
            shallow=False,
        )
    ]
    for pkg in skipped:
        benches = only[pkg.id] if only is not None else [pkg.bench]
        binary = bins / "head" / f"{pkg.id}.test"
        cwd = roots["head"] / pkg.module / pkg.package
        if not any(lists(binary, cwd, b) for b in benches):
            failures[("head", pkg.id)] = "the -bench pattern matches no benchmark"
    packages = [pkg for pkg in packages if pkg not in skipped]
    for r in range(rounds):
        order = list(roots.items())
        if r % 2:
            order.reverse()
        for pkg in packages:
            benches = only[pkg.id] if only is not None else [pkg.bench]
            for build_name, root in order:
                if (build_name, pkg.id) in failures:
                    continue
                binary = out / "bin" / build_name / f"{pkg.id}.test"
                if r > 0 and (err := build(root, pkg, binary, seed + r)):
                    failures[(build_name, pkg.id)] = err
                    continue
                print(
                    f"Round {r + 1}/{rounds}: {build_name} {pkg.id}, layout {seed + r}",
                    flush=True,
                )
                for bench in benches:
                    err = run(
                        binary,
                        root / pkg.module / pkg.package,
                        bench,
                        benchtime,
                        out / build_name / f"{pkg.id}.txt",
                    )
                    if err:
                        failures[(build_name, pkg.id)] = err
                        break
    return failures, skipped


def compare(out: Path, pkg: Package) -> dict[str, dict[str, Measure]]:
    """Compares the output of both checkouts for pkg with benchstat."""
    files = [out / build / f"{pkg.id}.txt" for build in ("base", "head")]
    files = [f for f in files if f.exists() and f.stat().st_size > 0]
    if not files or files[-1].parent.name != "head":
        return {}
    result = subprocess.run(
        ["benchstat", "-format", "csv", *map(str, files)],
        capture_output=True,
        text=True,
        check=True,
    )
    return parse(result.stdout)


def unmeasured(results: dict[str, dict[str, dict[str, Measure]]]) -> list[str]:
    """Returns the id of each package with no head measure, such as one whose -bench
    pattern matches no benchmark."""
    return [
        pkg_id
        for pkg_id, found in results.items()
        if not any(m.head is not None for ms in found.values() for m in ms.values())
    ]


def value(unit: str, v: float | None) -> str:
    """Formats one measure in its unit."""
    if v is None:
        return "-"
    if unit == "sec/op":
        for suffix, scale in (("s", 1e9), ("ms", 1e6), ("µs", 1e3)):
            if v * 1e9 >= scale:
                return f"{v * 1e9 / scale:.3g} {suffix}"
        return f"{v * 1e9:.3g} ns"
    if unit == "B/op":
        return f"{v:.0f} B"
    return f"{v:.10g}"


def cell(unit: str, m: Measure | None) -> str:
    """Formats the base, head, and change of one measure."""
    if m is None:
        return "-"
    text = f"{value(unit, m.base)} → {value(unit, m.head)}"
    if m.base and m.head is not None:
        text += f" ({(m.head - m.base) / m.base * 100:+.1f}%)"
    if regressed(unit, m):
        text = f"**{text}**"
    return text


def table(
    results: dict[str, dict[str, dict[str, Measure]]], skipped: list[Package]
) -> str:
    """Returns a Markdown table of every benchmark, regressions first, and the skipped
    packages."""
    rows = []
    for pkg_id, found in results.items():
        for name, measures in found.items():
            bad = any(regressed(u, m) for u, m in measures.items())
            cells = " | ".join(cell(u, measures.get(u)) for u in UNITS)
            rows.append((not bad, pkg_id, name, f"| `{pkg_id}` | `{name}` | {cells} |"))
    lines = []
    if skipped:
        names = ", ".join(f"`{p.id}`" for p in skipped)
        lines += [f"Skipped, with the same test binary in base and head: {names}.", ""]
    return "\n".join(
        [
            *lines,
            "Medians of base → head. Bold regresses with p < 0.05: allocations over "
            "0.5%, or time or bytes over 2% and 20 ns or 16 B.",
            "",
            "| Package | Benchmark | Time | Bytes | Allocations |",
            "| --- | --- | --- | --- | --- |",
            *(row[-1] for row in sorted(rows)),
        ]
    )


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("base", type=Path)
    parser.add_argument("head", type=Path)
    parser.add_argument("out", type=Path)
    parser.add_argument("--manifest", type=Path, required=True)
    parser.add_argument("--rounds", type=int, default=10)
    parser.add_argument("--benchtime", default="1s")
    parser.add_argument("--seed", type=int, default=random.randrange(1, 1 << 31))
    parser.add_argument("--only", type=Path)
    parser.add_argument("--flagged", type=Path)
    parser.add_argument("--advisory", action="store_true")
    args = parser.parse_args(argv)
    if args.seed < 1:
        parser.error("--seed must be at least 1, as 0 turns the random layout off")
    packages = [Package(**p) for p in json.loads(args.manifest.read_text())]
    only = None
    if args.only:
        only = json.loads(args.only.read_text())
        packages = [p for p in packages if p.id in only]
        only = {k: [pattern(n) for n in v] for k, v in only.items()}
    roots = {"base": args.base.resolve(), "head": args.head.resolve()}
    failures, skipped = measure(
        roots, args.out, packages, only, args.rounds, args.benchtime, args.seed
    )
    results = {p.id: compare(args.out, p) for p in packages if p not in skipped}
    for pkg_id in unmeasured(results):
        failures.setdefault(("head", pkg_id), "the head measured no benchmark")
    report = table(results, skipped)
    print(report)
    title = "Go benchmarks, rerun" if args.only else "Go benchmarks"
    if summary := os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(summary, "a") as f:
            f.write(f"## {title}\n\n{report}\n")
    flagged = {
        pkg_id: sorted(
            n for n, ms in found.items() if any(regressed(u, m) for u, m in ms.items())
        )
        for pkg_id, found in results.items()
    }
    flagged = {k: v for k, v in flagged.items() if v}
    if args.flagged:
        args.flagged.write_text(json.dumps(flagged))
    level = "warning" if args.advisory or args.flagged else "error"
    for pkg_id, names in flagged.items():
        for name in names:
            print(f"::{level}::{pkg_id} {name} regressed")
    for (build_name, pkg_id), error in sorted(failures.items()):
        kind = "error" if build_name == "head" else "warning"
        print(f"::{kind}::{build_name} {pkg_id} failed: {error[-500:]!r}")
    head_failed = any(b == "head" for b, _ in failures)
    failed = flagged and not args.advisory and not args.flagged
    return 1 if head_failed or failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
