#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from pathlib import Path

import pytest

from check_dead_code_go import (
    FILES,
    Build,
    Function,
    Run,
    combine,
    compare,
    main,
    parse_compiled,
    parse_dead,
    to_baseline,
)

FAKE_DEADCODE = """#!/usr/bin/env bash
echo "$GOOS deadcode $*" >> ../calls.txt
cat "dead-$GOOS.json" 2>/dev/null || cat dead.json
"""
FAKE_GO = f"""#!/usr/bin/env bash
if [ "$1" = install ]; then
  cat > "$GOBIN/deadcode" <<'EOF'
{FAKE_DEADCODE}EOF
  chmod +x "$GOBIN/deadcode"
else
  echo "$GOOS go $*" >> ../calls.txt
  cat "compiled-$GOOS.txt" 2>/dev/null || cat compiled.txt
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


class TestCombine:
    """Tests which functions the runs together count as dead."""

    def test_should_report_a_function_every_compiling_run_reports(self) -> None:
        dead = fn("ex.com/x", "F")
        runs = [
            Run(dead=[dead], compiled={"x/go/a.go"}),
            Run(dead=[dead], compiled={"x/go/a.go", "core/b.go"}),
            Run(dead=[], compiled={"x/go/a_windows.go"}),
        ]
        assert combine(runs) == [dead]

    def test_should_keep_a_function_another_module_reaches(self) -> None:
        runs = [
            Run(dead=[fn("ex.com/x", "F")], compiled={"x/go/a.go"}),
            Run(dead=[], compiled={"x/go/a.go", "core/b.go"}),
        ]
        assert combine(runs) == []


class TestCompare:
    """Tests comparing the findings with the baseline."""

    def test_should_return_new_findings_and_stale_entries(self) -> None:
        found = [fn("ex.com/x", "F"), fn("ex.com/x", "G")]
        baseline = {"ex.com/x": ["F", "Gone"]}
        assert compare(found, baseline) == ([fn("ex.com/x", "G")], ["ex.com/x.Gone"])

    def test_should_pass_when_the_baseline_matches(self) -> None:
        found = [fn("ex.com/x", "F")]
        assert compare(found, to_baseline(found)) == ([], [])


class TestToBaseline:
    """Tests building a baseline from the findings."""

    def test_should_group_sorted_names_by_package(self) -> None:
        found = [fn("ex.com/y", "B"), fn("ex.com/x", "Z"), fn("ex.com/x", "A")]
        assert to_baseline(found) == {"ex.com/x": ["A", "Z"], "ex.com/y": ["B"]}


class Repo:
    """A repository of two modules, with a fake `go` that installs a fake `deadcode`.
    Each module's `dead.json` and `compiled.txt` hold what the tools print in it, and
    a `-<GOOS>` file overrides either one for one GOOS. Every function is in
    `x/a.go`. `calls.txt` logs each call."""

    def __init__(self, root: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        self.root = root
        bin_dir = root / "bin"
        bin_dir.mkdir()
        go = bin_dir / "go"
        go.write_text(FAKE_GO)
        go.chmod(0o755)
        (root / ".github").mkdir()
        (root / "scripts").mkdir()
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

    @property
    def baseline(self) -> Path:
        return self.root / ".github" / "dead-code-go.json"


def run(root: Path, *args: str) -> None:
    main(
        list(args),
        root=root,
        modules=("x", "core"),
        builds=(Build(goos="linux"), Build(goos="windows", tags="invariants")),
    )


class TestMain:
    """Tests the check end to end with fake Go tools."""

    def test_should_write_the_functions_no_module_reaches(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        run(tmp_path, "--write")
        assert json.loads(repo.baseline.read_text()) == {"ex.com/x": ["F"]}

    def test_should_pass_when_the_baseline_lists_every_finding(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.baseline.write_text('{"ex.com/x": ["F"]}')
        run(tmp_path)

    def test_should_fail_on_new_and_stale_entries(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.baseline.write_text('{"ex.com/x": ["Gone"]}')
        with pytest.raises(SystemExit) as raised:
            run(tmp_path)
        assert raised.value.code == 1
        assert capsys.readouterr().out.splitlines() == [
            "x/a.go:2: ex.com/x.F is unreachable",
            ".github/dead-code-go.json: ex.com/x.Gone is no longer dead; remove it",
        ]

    def test_should_keep_a_function_another_build_reaches(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.module("x", {"ex.com/x": ["G"]}, {"x/a.go"}, goos="windows")
        repo.module("core", {}, {"x/a.go", "core/b.go"}, goos="windows")
        run(tmp_path, "--write")
        assert json.loads(repo.baseline.read_text()) == {}
        calls = (tmp_path / "calls.txt").read_text().splitlines()
        assert calls[:4] == [
            "linux deadcode -test -json -tags= -filter ^github\\.com/synnaxlabs/ ./...",
            f"linux go list -deps -test -tags= -f {FILES} ./...",
            "windows deadcode -test -json -tags=invariants -filter "
            "^github\\.com/synnaxlabs/ ./...",
            f"windows go list -deps -test -tags=invariants -f {FILES} ./...",
        ]

    def test_should_report_a_function_in_a_file_another_build_leaves_out(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.module("x", {}, set(), goos="windows")
        repo.module("core", {}, {"core/b.go"}, goos="windows")
        run(tmp_path, "--write")
        assert json.loads(repo.baseline.read_text()) == {"ex.com/x": ["F"]}
