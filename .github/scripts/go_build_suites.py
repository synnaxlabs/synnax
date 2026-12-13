#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Builds the test binary of each Go test suite as `ginkgo build` does, and records the
time each build takes.

Each suite builds with `go test -c` into `<suite>/<folder>.test`. The first suite builds
alone, so the packages that most suites share are in the build cache before the other
suites build in parallel. A time is the wall time of one build, so it includes the
packages that no earlier build put in the cache. The times file has one line per suite
that built, `<suite>\\t<seconds>`, in the order of the arguments. A result prints, and
its line is in the times file, as soon as its suite and every suite before it have
built, so a step that stops early keeps them.

Usage: go_build_suites.py [--jobs N] [--times FILE] [--flag F]... <suite>...
"""

import argparse
import os
import subprocess
import sys
import time
from collections.abc import Callable, Iterator, Sequence
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from pathlib import Path, PurePosixPath
from typing import TextIO


@dataclass(frozen=True)
class Result:
    """The result of the build of one suite."""

    suite: str
    seconds: float
    output: str
    built: bool


Runner = Callable[[list[str]], subprocess.CompletedProcess[str]]


def run(command: list[str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        command, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True
    )


def binary(suite: str) -> str:
    """Returns the path of the test binary of a suite, which the test step runs."""
    path = PurePosixPath(suite)
    name = path.name if path.name not in ("", ".") else Path.cwd().name
    return str(path / f"{name}.test")


def command(suite: str, flags: Sequence[str]) -> list[str]:
    return ["go", "test", "-c", "-o", binary(suite), *flags, suite]


def build(
    suite: str,
    flags: Sequence[str],
    runner: Runner = run,
    clock: Callable[[], float] = time.monotonic,
) -> Result:
    start = clock()
    done = runner(command(suite, flags))
    return Result(suite, clock() - start, done.stdout or "", done.returncode == 0)


def build_all(
    suites: Sequence[str],
    flags: Sequence[str],
    jobs: int,
    runner: Runner = run,
    clock: Callable[[], float] = time.monotonic,
) -> Iterator[Result]:
    """Builds each suite and yields each result in the order of the suites, as soon as
    that suite and every suite before it have built."""
    if not suites:
        return
    yield build(suites[0], flags, runner, clock)
    with ThreadPoolExecutor(max_workers=jobs) as pool:
        yield from pool.map(lambda s: build(s, flags, runner, clock), suites[1:])


def line(result: Result) -> str:
    return f"{result.suite}\t{result.seconds:.1f}\n"


def main(argv: Sequence[str] | None = None, runner: Runner = run) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--jobs", type=int, default=2)
    parser.add_argument("--times", type=Path)
    parser.add_argument("--flag", action="append", default=[], dest="flags")
    parser.add_argument("suites", nargs="*")
    args = parser.parse_args(argv)
    if args.jobs < 1:
        parser.error("--jobs must be at least 1")
    times = open(os.devnull, "w") if args.times is None else create(args.times)
    passed = True
    with times:
        for r in build_all(args.suites, args.flags, args.jobs, runner):
            if r.built:
                print(f"Compiled {binary(r.suite)} in {r.seconds:.1f}s", flush=True)
                times.write(line(r))
                times.flush()
            else:
                print(f"Failed to compile {r.suite}:\n{r.output}", flush=True)
                passed = False
    return 0 if passed else 1


def create(path: Path) -> TextIO:
    path.parent.mkdir(parents=True, exist_ok=True)
    return path.open("w")


if __name__ == "__main__":
    sys.exit(main())
