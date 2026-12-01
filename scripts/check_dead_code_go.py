#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reports Go functions that no main package or test reaches.

Runs `deadcode` in each Go module for each build in `BUILDS`. A function is dead only
when no run that compiles its file reaches it, so a function that another module or
platform calls is live. The `driver` and `console` tags embed build outputs, so no run
sets them: a helper that only their files call belongs in those files. Fails on a dead
function that the baseline does not list, and on a listed function that is no longer
dead. `--write` sets the baseline to the current findings.

    uv run --project scripts scripts/check_dead_code_go.py [--write]
"""

import argparse
import json
import os
import subprocess
import sys
import tempfile
from collections import Counter
from collections.abc import Iterable
from dataclasses import dataclass
from pathlib import Path

MODULES = (
    "alamos/go",
    "arc/go",
    "cesium",
    "core",
    "freighter/go",
    "freighter/integration",
    "gorp",
    "oracle",
    "x/go",
)
DEADCODE = "golang.org/x/tools/cmd/deadcode@v0.53.0"
FILTER = r"^github\.com/synnaxlabs/"
BASELINE = ".github/dead-code-go.json"
FILES = '{{range .GoFiles}}{{$.Dir}}/{{.}}{{"\\n"}}{{end}}'
"""The `go list` template that prints the path of each Go file a package compiles. With
`-test`, only the test variants that the run builds list the test files."""
ROOT = Path(__file__).resolve().parents[1]


@dataclass(frozen=True, kw_only=True)
class Build:
    goos: str
    tags: str = ""


BUILDS = (
    Build(goos="linux"),
    Build(goos="windows", tags="invariants"),
    Build(goos="darwin"),
)


@dataclass(frozen=True, kw_only=True, order=True)
class Function:
    package: str
    name: str
    path: str
    """The file that declares the function, relative to the repository."""
    line: int

    def __str__(self) -> str:
        return f"{self.path}:{self.line}: {self.package}.{self.name} is unreachable"


@dataclass(frozen=True, kw_only=True)
class Run:
    """The result of `deadcode` in one module."""

    dead: list[Function]
    compiled: set[str]
    """The files the run compiled, relative to the repository."""


def parse_dead(output: str, root: Path, module: str) -> list[Function]:
    """Returns the functions in the JSON output of `deadcode -json` run in module.
    `deadcode` prints paths under the module relative to it."""
    return [
        Function(
            package=pkg["Path"],
            name=fn["Name"],
            path=(root / module / fn["Position"]["File"]).relative_to(root).as_posix(),
            line=fn["Position"]["Line"],
        )
        for pkg in json.loads(output) or []
        for fn in pkg["Funcs"]
    ]


def parse_compiled(output: str, root: Path) -> set[str]:
    """Returns the files under root among the absolute paths that `go list` prints."""
    return {
        Path(line).relative_to(root).as_posix()
        for line in output.splitlines()
        if Path(line).is_relative_to(root)
    }


def analyze(root: Path, module: str, build: Build, deadcode: Path) -> Run:
    def go(*args: str) -> str:
        return subprocess.run(
            args,
            cwd=root / module,
            env={**os.environ, "GOOS": build.goos},
            check=True,
            stdout=subprocess.PIPE,
            text=True,
        ).stdout

    tags = f"-tags={build.tags}"
    return Run(
        dead=parse_dead(
            go(str(deadcode), "-test", "-json", tags, "-filter", FILTER, "./..."),
            root,
            module,
        ),
        compiled=parse_compiled(
            go("go", "list", "-deps", "-test", tags, "-f", FILES, "./..."), root
        ),
    )


def combine(runs: Iterable[Run]) -> list[Function]:
    """Returns the functions that every run that compiles their file reports dead."""
    runs = list(runs)
    compiles = Counter(p for r in runs for p in r.compiled)
    reports = Counter(f for r in runs for f in r.dead)
    return sorted(f for f, n in reports.items() if n == compiles[f.path])


def compare(
    found: list[Function], baseline: dict[str, list[str]]
) -> tuple[list[Function], list[str]]:
    """Returns the found functions that the baseline does not list, and the baseline
    entries that are no longer dead."""
    listed = {(p, n) for p, names in baseline.items() for n in names}
    keys = {(f.package, f.name) for f in found}
    new = [f for f in found if (f.package, f.name) not in listed]
    stale = [f"{p}.{n}" for p, n in sorted(listed - keys)]
    return new, stale


def to_baseline(found: list[Function]) -> dict[str, list[str]]:
    baseline: dict[str, list[str]] = {}
    for f in found:
        baseline.setdefault(f.package, []).append(f.name)
    return {p: sorted(set(names)) for p, names in sorted(baseline.items())}


def main(
    argv: list[str] | None = None,
    *,
    root: Path = ROOT,
    modules: Iterable[str] = MODULES,
    builds: Iterable[Build] = BUILDS,
) -> None:
    """Runs the check in the repository at root. Exits with 1 when it fails."""
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument(
        "--write", action="store_true", help="set the baseline to the findings"
    )
    args = parser.parse_args(argv)
    with tempfile.TemporaryDirectory() as bin_dir:
        subprocess.run(
            ["go", "install", DEADCODE],
            env={**os.environ, "GOBIN": bin_dir},
            check=True,
        )
        deadcode = Path(bin_dir) / ("deadcode.exe" if os.name == "nt" else "deadcode")
        found = combine(analyze(root, m, b, deadcode) for m in modules for b in builds)
    path = root / BASELINE
    if args.write:
        path.write_text(json.dumps(to_baseline(found), indent=2) + "\n")
        print(f"Wrote {len(found)} functions to {BASELINE}")
        return
    new, stale = compare(found, json.loads(path.read_text()))
    for f in new:
        print(f)
    for s in stale:
        print(f"{BASELINE}: {s} is no longer dead; remove it")
    if new or stale:
        print(
            f"{len(new)} new dead functions, {len(stale)} stale baseline entries. "
            "Remove the new dead code. After you remove listed code, run with --write.",
            file=sys.stderr,
        )
        sys.exit(1)


if __name__ == "__main__":
    main()
