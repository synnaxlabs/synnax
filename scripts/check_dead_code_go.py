#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reports Go functions that no program reaches.

Runs `deadcode` in each Go module for each build in `BUILDS`. The roots are the `main`
packages and the golangci-lint plugins that the module's `.custom-gcl.yaml` builds from
the module. Tests are not roots. A function is dead only when no run that compiles its
file reaches it, so a function that another module or platform calls is live. A file
that no run compiles is dead as a whole, unless a generator writes it. Findings in
`testutil` packages and `testdata` folders are left out. Fails on any dead function or
file.

    uv run --project scripts scripts/check_dead_code_go.py
"""

import json
import os
import re
import shutil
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
DEADCODE = "golang.org/x/tools/cmd/deadcode@v0.54.0"
FILTER = r"^github\.com/synnaxlabs/"
FILES = '{{range .GoFiles}}{{$.Dir}}/{{.}}{{"\\n"}}{{end}}'
"""The `go list` template that prints the path of each Go file a package compiles."""
MAINS = '{{if eq .Name "main"}}{{.ImportPath}}{{"\\n"}}{{end}}'
"""The `go list` template that prints the import path of each `main` package."""
ROOT = Path(__file__).resolve().parents[1]
GENERATED = (".gen.go", ".pb.go")
"""The endings of the names of generated files. Oracle writes the Go files of each
schema, also of one that only other languages use."""
PLUGINS = ".custom-gcl.yaml"
ROOTS = "_dead_code_roots"
"""The name prefix of the temporary folder of the `main` package that imports the
plugins. The `go` tool leaves a folder that starts with `_` out of `./...`."""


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
    """The files the programs of the run compile, relative to the repository."""
    listed: set[str]
    """The files of the module's own packages, relative to the repository."""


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


def parse_plugins(config: str) -> list[str]:
    """Returns the import path of each plugin in config, a `.custom-gcl.yaml`, that it
    builds from the module that holds config."""
    plugins: list[str] = []
    entries = re.split(r"^\s*- ", config, flags=re.MULTILINE)[1:]
    for entry in entries:
        fields = dict(re.findall(r"(\w+):\s*\"?([^\"\n]*)\"?", entry))
        if fields.get("path") == "." and "import" in fields:
            plugins.append(fields["import"])
    return plugins


def write_roots(module: Path, plugins: list[str]) -> Path:
    """Writes a `main` package in a new folder of module that imports each plugin, so
    its `init` registration is a root. Returns the folder."""
    path = Path(tempfile.mkdtemp(prefix=ROOTS, dir=module))
    imports = "".join(f'\t_ "{p}"\n' for p in plugins)
    (path / "main.go").write_text(
        f"package main\n\nimport (\n{imports})\n\nfunc main() {{}}\n"
    )
    return path


def excluded(path: str) -> bool:
    """Reports whether the file at path is in a testutil package or a testdata folder,
    which only specs use."""
    parts = path.split("/")
    return "testutil" in parts or "testdata" in parts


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
    config = root / module / PLUGINS
    plugins = parse_plugins(config.read_text()) if config.exists() else []
    listed = parse_compiled(go("go", "list", tags, "-f", FILES, "./..."), root)
    patterns = ["./..."]
    roots = write_roots(root / module, plugins) if plugins else None
    if roots:
        patterns.append(f"./{roots.name}")
    try:
        mains = go("go", "list", tags, "-f", MAINS, *patterns).split()
        if not mains:
            # deadcode fails with no main package. Other modules' runs cover the code.
            return Run(dead=[], compiled=set(), listed=listed)
        return Run(
            dead=parse_dead(
                go(str(deadcode), "-json", tags, "-filter", FILTER, *mains),
                root,
                module,
            ),
            compiled=parse_compiled(
                go("go", "list", "-deps", tags, "-f", FILES, *mains), root
            ),
            listed=listed,
        )
    finally:
        if roots:
            shutil.rmtree(roots)


def combine(runs: Iterable[Run]) -> list[str]:
    """Returns a finding for each function that every run that compiles its file
    reports dead, and for each file that no run compiles and no generator writes."""
    runs = list(runs)
    compiles = Counter(p for r in runs for p in r.compiled)
    reports = Counter(f for r in runs for f in r.dead)
    dead = sorted(
        f for f, n in reports.items() if n == compiles[f.path] and not excluded(f.path)
    )
    files = sorted(
        p
        for p in {p for r in runs for p in r.listed}
        if not compiles[p] and not excluded(p) and not p.endswith(GENERATED)
    )
    return [str(f) for f in dead] + [
        f"{p}: no program compiles this file" for p in files
    ]


def main(
    *,
    root: Path = ROOT,
    modules: Iterable[str] = MODULES,
    builds: Iterable[Build] = BUILDS,
) -> None:
    """Runs the check in the repository at root. Exits with 1 when it fails."""
    with tempfile.TemporaryDirectory() as bin_dir:
        subprocess.run(
            ["go", "install", DEADCODE],
            env={**os.environ, "GOBIN": bin_dir},
            check=True,
        )
        deadcode = Path(bin_dir) / ("deadcode.exe" if os.name == "nt" else "deadcode")
        found = combine(analyze(root, m, b, deadcode) for m in modules for b in builds)
    for f in found:
        print(f)
    if found:
        print(f"{len(found)} dead functions or files. Remove them.", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
