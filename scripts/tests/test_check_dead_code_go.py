#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import re
from pathlib import Path

import pytest
from scripts_common import write_stubs

from check_dead_code_go import (
    FILES,
    Build,
    Function,
    Run,
    combine,
    main,
    parse_compiled,
    parse_dead,
    parse_plugins,
)

FAKE_DEADCODE = """#!/usr/bin/env bash
echo "$GOOS deadcode $*" >> ../calls.txt
cat _dead_code_roots*/main.go >> ../roots.txt 2>/dev/null
cat "dead-$GOOS.json" 2>/dev/null || cat dead.json
"""
FAKE_GO = f"""#!/usr/bin/env bash
if [ "$1" = install ]; then
  cat > "$GOBIN/deadcode" <<'EOF'
{FAKE_DEADCODE}EOF
  chmod +x "$GOBIN/deadcode"
elif [[ "$*" == *'.Name'* ]]; then
  cat mains.txt 2>/dev/null || echo ex.com/main
  for roots in _dead_code_roots*/; do
    [ ! -d "$roots" ] || echo "ex.com/${{roots%/}}"
  done
elif [[ "$*" == *-deps* ]]; then
  echo "$GOOS go $*" >> ../calls.txt
  cat "compiled-$GOOS.txt" 2>/dev/null || cat compiled.txt
else
  cat listed.txt 2>/dev/null || true
fi
"""


def fn(package: str, name: str) -> Function:
    return Function(package=package, name=name, path="x/go/a.go", line=1)


class TestParseDead:
    """Tests reading the functions in `deadcode` output."""

    def test_should_resolve_module_relative_and_absolute_paths(
        self, tmp_path: Path
    ) -> None:
        output = json.dumps(
            [
                {
                    "Path": "ex.com/a",
                    "Funcs": [
                        {"Name": "F", "Position": {"File": "a/f.go", "Line": 3}},
                        {
                            "Name": "T.M",
                            "Position": {"File": f"{tmp_path}/x/go/m.go", "Line": 9},
                        },
                    ],
                }
            ]
        )
        assert parse_dead(output, tmp_path, "core") == [
            Function(package="ex.com/a", name="F", path="core/a/f.go", line=3),
            Function(package="ex.com/a", name="T.M", path="x/go/m.go", line=9),
        ]

    def test_should_read_null_as_no_functions(self, tmp_path: Path) -> None:
        assert parse_dead("null", tmp_path, "core") == []


class TestParseCompiled:
    """Tests reading the compiled files in `go list` output."""

    def test_should_keep_the_files_under_the_root(self, tmp_path: Path) -> None:
        output = (
            f"{tmp_path}/x/go/a.go\n/go/pkg/mod/ex.com/b.go\n{tmp_path}/core/c.go\n"
        )
        assert parse_compiled(output, tmp_path) == {"x/go/a.go", "core/c.go"}


CONFIG = """version: "v2.15.0"
plugins:
  - module: "github.com/synnaxlabs/x"
    import: "github.com/synnaxlabs/x/analyzers/must"
    path: .
  - module: "github.com/synnaxlabs/x"
    import: "github.com/synnaxlabs/x/analyzers/set"
    path: ../x/go
"""


class TestParsePlugins:
    """Tests reading the plugins of a `.custom-gcl.yaml`."""

    def test_should_return_the_plugins_built_from_the_module(self) -> None:
        assert parse_plugins(CONFIG) == ["github.com/synnaxlabs/x/analyzers/must"]

    def test_should_return_no_plugins_for_a_config_without_any(self) -> None:
        assert parse_plugins('version: "v2.15.0"\n') == []


class TestCombine:
    """Tests which functions the runs together count as dead."""

    def test_should_report_a_function_every_compiling_run_reports(self) -> None:
        dead = fn("ex.com/x", "F")
        runs = [
            Run(dead=[dead], compiled={"x/go/a.go"}, listed=set()),
            Run(dead=[dead], compiled={"x/go/a.go", "core/b.go"}, listed=set()),
            Run(dead=[], compiled={"x/go/a_windows.go"}, listed=set()),
        ]
        assert combine(runs) == [str(dead)]

    @pytest.mark.parametrize(
        "dead",
        [
            Function(
                package="ex.com/x/testutil", name="F", path="x/go/testutil/a.go", line=1
            ),
            Function(package="ex.com/x", name="F", path="x/go/testdata/a.go", line=1),
        ],
    )
    def test_should_leave_out_testutil_and_testdata(self, dead: Function) -> None:
        assert combine([Run(dead=[dead], compiled={dead.path}, listed=set())]) == []

    def test_should_report_a_file_no_run_compiles(self) -> None:
        runs = [
            Run(dead=[], compiled={"x/go/a.go"}, listed={"x/go/a.go", "x/go/b/b.go"}),
            Run(dead=[], compiled=set(), listed={"x/go/testutil/t.go"}),
        ]
        assert combine(runs) == ["x/go/b/b.go: no program compiles this file"]

    def test_should_leave_out_a_generated_file_no_run_compiles(self) -> None:
        listed = {"x/go/b/types.gen.go", "x/go/b/pb/b.pb.go"}
        assert combine([Run(dead=[], compiled=set(), listed=listed)]) == []

    def test_should_report_a_dead_function_in_a_generated_file(self) -> None:
        dead = Function(package="ex.com/x", name="F", path="x/go/a.gen.go", line=1)
        runs = [Run(dead=[dead], compiled={"x/go/a.gen.go"}, listed=set())]
        assert combine(runs) == [str(dead)]

    def test_should_keep_a_function_another_module_reaches(self) -> None:
        runs = [
            Run(dead=[fn("ex.com/x", "F")], compiled={"x/go/a.go"}, listed=set()),
            Run(dead=[], compiled={"x/go/a.go", "core/b.go"}, listed=set()),
        ]
        assert combine(runs) == []


class Repo:
    """A repository of two modules, with a fake `go` that installs a fake `deadcode`.
    Each module's `dead.json` and `compiled.txt` hold what the tools print in it, and
    a `-<GOOS>` file overrides either one for one GOOS. Every function is in
    `x/a.go`. `calls.txt` logs each call."""

    def __init__(self, root: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        self.root = root
        bin_dir = write_stubs(root / "bin", {"go": FAKE_GO})
        monkeypatch.setenv("PATH", f"{bin_dir}:/usr/bin:/bin")
        self.module("x", {"ex.com/x": ["F", "G"]}, {"x/a.go"})
        self.module("core", {"ex.com/x": ["F"]}, {"x/a.go", "core/b.go"})

    def module(
        self,
        name: str,
        dead: dict[str, list[str]],
        compiled: set[str],
        goos: str = "",
    ) -> None:
        path = self.root / name
        path.mkdir(exist_ok=True)
        suffix = f"-{goos}" if goos else ""
        (path / f"dead{suffix}.json").write_text(
            json.dumps(
                [
                    {
                        "Path": p,
                        "Funcs": [
                            {
                                "Name": n,
                                "Position": {
                                    "File": str(self.root / "x/a.go"),
                                    "Line": 2,
                                },
                            }
                            for n in names
                        ],
                    }
                    for p, names in dead.items()
                ]
            )
        )
        (path / f"compiled{suffix}.txt").write_text(
            "".join(f"{self.root / f}\n" for f in sorted(compiled))
        )


def run(root: Path) -> None:
    main(
        root=root,
        modules=("x", "core"),
        builds=(Build(goos="linux"), Build(goos="windows", tags="invariants")),
    )


class TestMain:
    """Tests the check end to end with fake Go tools."""

    def test_should_fail_on_the_functions_no_module_reaches(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        Repo(tmp_path, monkeypatch)
        with pytest.raises(SystemExit) as raised:
            run(tmp_path)
        assert raised.value.code == 1
        assert capsys.readouterr().out.splitlines() == [
            "x/a.go:2: ex.com/x.F is unreachable",
        ]

    def test_should_pass_when_no_function_is_dead(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.module("x", {}, {"x/a.go"})
        repo.module("core", {}, {"x/a.go", "core/b.go"})
        run(tmp_path)
        assert capsys.readouterr().out == ""

    def test_should_keep_a_function_another_build_reaches(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.module("x", {"ex.com/x": ["G"]}, {"x/a.go"}, goos="windows")
        repo.module("core", {}, {"x/a.go", "core/b.go"}, goos="windows")
        run(tmp_path)
        calls = (tmp_path / "calls.txt").read_text().splitlines()
        assert calls[:4] == [
            "linux deadcode -json -tags= -filter ^github\\.com/synnaxlabs/ ex.com/main",
            f"linux go list -deps -tags= -f {FILES} ex.com/main",
            "windows deadcode -json -tags=invariants -filter "
            "^github\\.com/synnaxlabs/ ex.com/main",
            f"windows go list -deps -tags=invariants -f {FILES} ex.com/main",
        ]

    def test_should_report_a_function_in_a_file_another_build_leaves_out(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.module("x", {}, set(), goos="windows")
        repo.module("core", {}, {"core/b.go"}, goos="windows")
        with pytest.raises(SystemExit):
            run(tmp_path)
        assert capsys.readouterr().out.splitlines() == [
            "x/a.go:2: ex.com/x.F is unreachable",
        ]

    def test_should_root_the_plugins_of_the_module(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        Repo(tmp_path, monkeypatch)
        (tmp_path / "x/.custom-gcl.yaml").write_text(CONFIG)
        with pytest.raises(SystemExit):
            run(tmp_path)
        calls = (tmp_path / "calls.txt").read_text().splitlines()
        roots = r"ex\.com/_dead_code_roots\w+"
        assert re.fullmatch(
            r"linux deadcode -json -tags= -filter \^github\\\.com/synnaxlabs/ "
            rf"ex\.com/main {roots}",
            calls[0],
        )
        assert re.fullmatch(
            rf"linux go list -deps -tags= -f {re.escape(FILES)} ex\.com/main {roots}",
            calls[1],
        )
        must = '\t_ "github.com/synnaxlabs/x/analyzers/must"\n'
        assert (
            (tmp_path / "roots.txt")
            .read_text()
            .startswith(f"package main\n\nimport (\n{must})")
        )
        assert not list((tmp_path / "x").glob("_dead_code_roots*"))

    def test_should_fail_on_a_file_no_program_compiles(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.module("x", {}, {"x/a.go"})
        repo.module("core", {}, {"x/a.go", "core/b.go"})
        (tmp_path / "x/listed.txt").write_text(
            f"{tmp_path}/x/a.go\n{tmp_path}/x/c.go\n"
        )
        with pytest.raises(SystemExit):
            run(tmp_path)
        assert capsys.readouterr().out.splitlines() == [
            "x/c.go: no program compiles this file",
        ]

    def test_should_skip_a_module_with_no_main_package(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        Repo(tmp_path, monkeypatch)
        (tmp_path / "core/mains.txt").write_text("")
        with pytest.raises(SystemExit):
            run(tmp_path)
        calls = (tmp_path / "calls.txt").read_text().splitlines()
        assert [c.split()[1] for c in calls] == ["deadcode", "go"] * 2
        assert capsys.readouterr().out.splitlines() == [
            "x/a.go:2: ex.com/x.F is unreachable",
            "x/a.go:2: ex.com/x.G is unreachable",
        ]
