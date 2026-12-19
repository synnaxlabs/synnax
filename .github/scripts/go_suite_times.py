#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Records the run seconds of each Go test suite in CI, and rebuilds the times file of
a module in `.github/go-suite-times` from the times that CI recorded.

`record` reads a Ginkgo JSON report and prints one line per suite that passed,
`<suite>\\t<seconds>`, with the suite path relative to the module directory.

`rebuild` downloads the `suite-times-<module>-*` artifacts of the newest successful
merge group runs of CI that hold them, 30 by default. Most merge groups skip the Go
tests and hold none, so it reads older runs until it has enough. Each artifact holds
the `build-<shard>.tsv` file of go_build_suites.py and the `run-<shard>.tsv` file of
`record`. The new file holds the median build and run seconds of each suite that a run
recorded. A suite with no record of one of the two keeps its time from the old file. A
suite that no run recorded drops out. Nothing runs `rebuild` on a schedule: a person
runs it now and then, from the repository root, and opens a pull request with the new
file:

    python3 .github/scripts/go_suite_times.py rebuild

Usage:
    go_suite_times.py record <report> [--root DIR]
    go_suite_times.py rebuild [--module NAME] [--runs N] [--out FILE]
"""

import argparse
import json
import os
import statistics
import subprocess
import sys
import tempfile
from collections.abc import Callable, Mapping, Sequence
from pathlib import Path
from typing import Any

SCRIPTS = Path(__file__).resolve().parent
TIMES = SCRIPTS.parent / "go-suite-times"
# The messages of gh run download for a run with no artifact that matches: the first
# when the run has other artifacts, the second when it has none.
NO_ARTIFACTS = (
    "no artifact matches any of the names or patterns provided",
    "no valid artifacts found",
)
# Most merge groups skip the Core tests, so the list holds more runs than it needs.
SEARCH = 10

Times = dict[str, tuple[float, float]]


def suite_runs(report: Sequence[Mapping[str, Any]], root: str) -> dict[str, float]:
    """Returns the run seconds of each suite that passed in a Ginkgo JSON report, by
    the path of the suite relative to root."""
    runs: dict[str, float] = {}
    for suite in report:
        if not suite.get("SuiteSucceeded"):
            continue
        rel = os.path.relpath(suite["SuitePath"], root)
        name = "." if rel == "." else f"./{rel}"
        runs[name] = suite["RunTime"] / 1e9
    return runs


def tsv(times: Mapping[str, float]) -> str:
    return "".join(f"{s}\t{t:.1f}\n" for s, t in times.items())


def parse_tsv(text: str) -> dict[str, float]:
    times: dict[str, float] = {}
    for line in text.splitlines():
        if line.strip():
            suite, seconds = line.split("\t")
            times[suite] = float(seconds)
    return times


def read_run(folder: Path) -> tuple[dict[str, float], dict[str, float]]:
    """Returns the build and run seconds of each suite that the artifacts of one CI run
    in folder hold."""
    builds: dict[str, float] = {}
    runs: dict[str, float] = {}
    for path in sorted(folder.rglob("*.tsv")):
        if path.name.startswith("build-"):
            builds.update(parse_tsv(path.read_text()))
        elif path.name.startswith("run-"):
            runs.update(parse_tsv(path.read_text()))
    return builds, runs


def medians(records: Sequence[Mapping[str, float]]) -> dict[str, float]:
    seconds: dict[str, list[float]] = {}
    for record in records:
        for suite, t in record.items():
            seconds.setdefault(suite, []).append(t)
    return {s: statistics.median(ts) for s, ts in seconds.items()}


def rebuild(
    builds: Sequence[Mapping[str, float]],
    runs: Sequence[Mapping[str, float]],
    old: Mapping[str, tuple[float, float]],
) -> Times:
    """Returns the median build and run seconds of each recorded suite, sorted by
    suite. A suite with no record of one of the two takes it from old, and a suite
    that has neither a record nor an old time of one of the two drops out."""
    build, run = medians(builds), medians(runs)
    times: Times = {}
    for suite in sorted(build.keys() | run.keys()):
        b = build.get(suite, old.get(suite, (None, None))[0])
        r = run.get(suite, old.get(suite, (None, None))[1])
        if b is not None and r is not None:
            times[suite] = (b, r)
    return times


def dump(times: Times) -> str:
    """Formats times as the files in go-suite-times hold them: one suite per line."""
    lines = [f"  {json.dumps(s)}: [{b:.1f}, {r:.1f}]" for s, (b, r) in times.items()]
    return "{\n" + ",\n".join(lines) + "\n}\n"


def load(path: Path) -> Times:
    if not path.exists():
        return {}
    return {s: (b, r) for s, (b, r) in json.loads(path.read_text()).items()}


Lister = Callable[[int], list[int]]
Downloader = Callable[[int, str, Path], bool]


def list_runs(limit: int) -> list[int]:
    """Returns the IDs of the newest successful merge group runs of CI, newest first."""
    out = subprocess.run(
        [
            "gh",
            "run",
            "list",
            "--workflow=ci.yaml",
            "--event=merge_group",
            "--status=success",
            f"--limit={limit}",
            "--json=databaseId",
        ],
        check=True,
        stdout=subprocess.PIPE,
        text=True,
    ).stdout
    return [run["databaseId"] for run in json.loads(out)]


def download(run: int, pattern: str, folder: Path) -> bool:
    """Downloads the artifacts of a run that match pattern into folder, and returns
    whether the run has any. A run with no match is normal: a merge group that
    changes no Go code skips the Go tests."""
    script = SCRIPTS / "download_run_artifacts.sh"
    done = subprocess.run(
        [str(script), str(run), pattern, str(folder)],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
    )
    if done.returncode == 0:
        return True
    if not any(message in done.stdout for message in NO_ARTIFACTS):
        print(f"Run {run}: {done.stdout.strip()}", file=sys.stderr)
    return False


def fetch(
    module: str, limit: int, lister: Lister, downloader: Downloader
) -> tuple[list[dict[str, float]], list[dict[str, float]]]:
    """Returns the build and run times of the newest `limit` runs that recorded the
    times of module."""
    builds: list[dict[str, float]] = []
    runs: list[dict[str, float]] = []
    found = 0
    with tempfile.TemporaryDirectory() as tmp:
        for run in lister(limit * SEARCH):
            if found == limit:
                break
            folder = Path(tmp) / str(run)
            if not downloader(run, f"suite-times-{module}-*", folder):
                continue
            found += 1
            b, r = read_run(folder)
            if b:
                builds.append(b)
            if r:
                runs.append(r)
    return builds, runs


def main(
    argv: Sequence[str] | None = None,
    lister: Lister = list_runs,
    downloader: Downloader = download,
) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    commands = parser.add_subparsers(dest="command", required=True)
    record = commands.add_parser("record")
    record.add_argument("report", type=Path)
    record.add_argument("--root", default=os.getcwd())
    build = commands.add_parser("rebuild")
    build.add_argument("--module", default="core")
    build.add_argument("--runs", type=int, default=30)
    build.add_argument("--out", type=Path)
    args = parser.parse_args(argv)
    if args.command == "record":
        report = json.loads(args.report.read_text())
        sys.stdout.write(tsv(suite_runs(report, args.root)))
        return 0
    if args.runs < 1:
        parser.error("--runs must be at least 1")
    out = args.out or TIMES / f"{args.module}.json"
    builds, runs = fetch(args.module, args.runs, lister, downloader)
    if not builds or not runs:
        print(f"No run holds the suite times of {args.module}.", file=sys.stderr)
        return 1
    times = rebuild(builds, runs, load(out))
    out.write_text(dump(times))
    print(
        f"Wrote {len(times)} suites to {out} from {len(builds)} runs of build times "
        f"and {len(runs)} runs of run times.",
        file=sys.stderr,
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
