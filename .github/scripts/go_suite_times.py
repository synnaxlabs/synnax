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

`record` reads the Ginkgo JSON reports of one shard and prints one line per suite that
passed, `<suite>\\t<seconds>`, with the suite path relative to the module directory. A
suite cut into parts adds up the run seconds of its parts. With `--split`, the files
file of the module, it also writes `<suite>\\t<file>\\t<seconds>` lines for the suites
that file names to `--files-out`.

`files` reads Ginkgo JSON reports of whole runs and writes the run seconds of each test
file of the named suites into the files file of a module, for go_shard_suites.py. A
spec counts under the file of its leaf node, or under `*` when that file is in another
folder. It makes the first files file of a module, from the module directory, after
a run of the suites with `--json-report`:

    python3 ../.github/scripts/go_suite_times.py files --module cesium --suite . \\
        ginkgo.json

`rebuild` downloads the `suite-times-<module>-*` artifacts of the newest successful
merge group runs of CI that hold them, 30 by default. Most merge groups skip the Go
tests and hold none, so it reads older runs until it has enough. Each artifact holds
the `build-<shard>.tsv` file of go_build_suites.py and the `run-<shard>.tsv` file of
`record`, and a split suite adds the `files-<shard>.tsv` file. The new file holds the
median build and run seconds of each suite that a run recorded, and the files file
beside it the median run seconds of each file of each split suite. A suite with no
record of one of the two keeps its time from the old file. A suite that no run
recorded drops out. Nothing runs `rebuild` on a schedule: a person runs it now and
then, from the repository root, and opens a pull request with the new files:

    python3 .github/scripts/go_suite_times.py rebuild

Usage:
    go_suite_times.py record <report>... [--root DIR] [--split FILE --files-out FILE]
    go_suite_times.py files <report>... --module NAME --suite PATH... [--root DIR]
        [--out FILE]
    go_suite_times.py rebuild [--module NAME] [--runs N] [--out FILE]
"""

from __future__ import annotations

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


def suite_name(path: str, root: str) -> str:
    rel = os.path.relpath(path, root)
    return "." if rel == "." else f"./{rel}"


def suite_runs(report: Sequence[Mapping[str, Any]], root: str) -> dict[str, float]:
    """Returns the run seconds of each suite that passed in Ginkgo JSON reports, by
    the path of the suite relative to root. A suite in several reports adds up their
    run seconds, and one that failed in any of them drops out."""
    runs: dict[str, float] = {}
    failed: set[str] = set()
    for suite in report:
        name = suite_name(suite["SuitePath"], root)
        if not suite.get("SuiteSucceeded"):
            failed.add(name)
            continue
        runs[name] = runs.get(name, 0.0) + suite["RunTime"] / 1e9
    return {s: t for s, t in runs.items() if s not in failed}


def file_runs(
    report: Sequence[Mapping[str, Any]], root: str, suites: Sequence[str]
) -> dict[str, dict[str, float]]:
    """Returns the run seconds of the specs of each test file of the named suites in
    Ginkgo JSON reports, by file name. A spec whose leaf node is in another folder
    counts under `*`. Only specs that passed in suites that passed count."""
    files: dict[str, dict[str, float]] = {s: {} for s in suites}
    for suite in report:
        name = suite_name(suite["SuitePath"], root)
        if name not in files or not suite.get("SuiteSucceeded"):
            continue
        for spec in suite.get("SpecReports") or []:
            if spec.get("LeafNodeType") != "It" or spec.get("State") != "passed":
                continue
            path = spec["LeafNodeLocation"]["FileName"]
            key = (
                os.path.basename(path)
                if os.path.dirname(path) == suite["SuitePath"]
                else "*"
            )
            seconds = files[name].get(key, 0.0) + spec["RunTime"] / 1e9
            files[name][key] = seconds
    return files


def dump_files(files: Mapping[str, Mapping[str, float]]) -> str:
    """Formats file times as the files files hold them: one suite per key, sorted."""
    return (
        json.dumps(
            {
                s: {f: round(t, 1) for f, t in sorted(fs.items())}
                for s, fs in sorted(files.items())
            },
            indent=2,
        )
        + "\n"
    )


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
    in folder hold. Each shard that runs a part of a suite builds all of it, so the
    run seconds of a suite add up over the shards, and its build seconds do not."""
    builds: dict[str, float] = {}
    runs: dict[str, float] = {}
    for path in sorted(folder.rglob("*.tsv")):
        if path.name.startswith("build-"):
            builds.update(parse_tsv(path.read_text()))
        elif path.name.startswith("run-"):
            for suite, seconds in parse_tsv(path.read_text()).items():
                runs[suite] = runs.get(suite, 0.0) + seconds
    return builds, runs


def file_tsv(files: Mapping[str, Mapping[str, float]]) -> str:
    return "".join(
        f"{s}\t{f}\t{t:.1f}\n"
        for s, fs in sorted(files.items())
        for f, t in sorted(fs.items())
    )


def read_files(folder: Path) -> dict[str, dict[str, float]]:
    """Returns the run seconds of each file of each split suite that the artifacts of
    one CI run in folder hold, added up over the shards that ran its parts."""
    files: dict[str, dict[str, float]] = {}
    for path in sorted(folder.rglob("files-*.tsv")):
        for line in path.read_text().splitlines():
            if not line.strip():
                continue
            suite, name, seconds = line.split("\t")
            per = files.setdefault(suite, {})
            per[name] = per.get(name, 0.0) + float(seconds)
    return files


def file_medians(
    records: Sequence[Mapping[str, Mapping[str, float]]],
) -> dict[str, dict[str, float]]:
    """Returns the median run seconds of each file of each suite over the runs that
    recorded the suite."""
    by_suite: dict[str, list[Mapping[str, float]]] = {}
    for record in records:
        for suite, files in record.items():
            by_suite.setdefault(suite, []).append(files)
    return {s: medians(runs) for s, runs in by_suite.items()}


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
) -> tuple[
    list[dict[str, float]], list[dict[str, float]], list[dict[str, dict[str, float]]]
]:
    """Returns the build, run, and file times of the newest `limit` runs that recorded
    the times of module."""
    builds: list[dict[str, float]] = []
    runs: list[dict[str, float]] = []
    files: list[dict[str, dict[str, float]]] = []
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
            f = read_files(folder)
            if f:
                files.append(f)
    return builds, runs, files


def main(
    argv: Sequence[str] | None = None,
    lister: Lister = list_runs,
    downloader: Downloader = download,
) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    commands = parser.add_subparsers(dest="command", required=True)
    record = commands.add_parser("record")
    record.add_argument("report", type=Path, nargs="+")
    record.add_argument("--root", default=os.getcwd())
    record.add_argument("--split", type=Path)
    record.add_argument("--files-out", type=Path)
    files = commands.add_parser("files")
    files.add_argument("report", type=Path, nargs="+")
    files.add_argument("--module", required=True)
    files.add_argument("--suite", action="append", required=True)
    files.add_argument("--root", default=os.getcwd())
    files.add_argument("--out", type=Path)
    build = commands.add_parser("rebuild")
    build.add_argument("--module", default="core")
    build.add_argument("--runs", type=int, default=30)
    build.add_argument("--out", type=Path)
    args = parser.parse_args(argv)
    if args.command in ("record", "files"):
        report = [s for path in args.report for s in json.loads(path.read_text())]
        if args.command == "record":
            sys.stdout.write(tsv(suite_runs(report, args.root)))
            if args.split and args.files_out and args.split.exists():
                split = list(json.loads(args.split.read_text()))
                args.files_out.write_text(file_tsv(file_runs(report, args.root, split)))
            return 0
        out = args.out or TIMES / f"{args.module}.files.json"
        out.write_text(dump_files(file_runs(report, args.root, args.suite)))
        print(
            f"Wrote the file times of {len(args.suite)} suites to {out}.",
            file=sys.stderr,
        )
        return 0
    if args.runs < 1:
        parser.error("--runs must be at least 1")
    out = args.out or TIMES / f"{args.module}.json"
    builds, runs, file_times = fetch(args.module, args.runs, lister, downloader)
    if not builds or not runs:
        print(f"No run holds the suite times of {args.module}.", file=sys.stderr)
        return 1
    times = rebuild(builds, runs, load(out))
    out.write_text(dump(times))
    if file_times:
        files_out = out.with_name(f"{out.stem}.files.json")
        files_out.write_text(dump_files(file_medians(file_times)))
        print(
            f"Wrote the file times of {len(file_times)} runs to {files_out}.",
            file=sys.stderr,
        )
    print(
        f"Wrote {len(times)} suites to {out} from {len(builds)} runs of build times "
        f"and {len(runs)} runs of run times.",
        file=sys.stderr,
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
