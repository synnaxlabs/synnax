#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import sys
from pathlib import Path

import pytest

import check_dead_code_py
from check_dead_code_py import Finding, compare, main, parse, roots, to_baseline

OUTPUT = "x/py/a.py:4: unused variable 'arg' (100% confidence)\n"
FAKE_UVX = """#!/usr/bin/env bash
echo "$@" > args.txt
cat vulture.out
echo vulture failed >&2
exit "$(cat vulture.code)"
"""


def finding(path: str, message: str, line: int = 1) -> Finding:
    return Finding(path=path, line=line, message=message)


class TestRoots:
    def test_should_drop_members_another_member_holds(self, tmp_path: Path) -> None:
        (tmp_path / "pyproject.toml").write_text(
            '[tool.uv.workspace]\nmembers = ["x/py", "scripts/common", "scripts"]\n'
        )
        assert roots(tmp_path) == ["scripts", "x/py"]


class TestParse:
    def test_should_read_each_finding(self) -> None:
        output = (
            "x/py/a.py:4: unused import 'os' (90% confidence)\n"
            "x/py/a.py:9: unreachable code after 'return' (100% confidence, 2 lines)\n"
        )
        assert parse(output) == [
            finding("x/py/a.py", "unused import 'os'", 4),
            finding("x/py/a.py", "unreachable code after 'return'", 9),
        ]

    def test_should_fail_on_an_unexpected_line(self) -> None:
        with pytest.raises(ValueError, match="unexpected vulture output"):
            parse("Traceback (most recent call last):\n")


class TestCompare:
    def test_should_ignore_line_moves(self) -> None:
        baseline = {"a.py": ["unused variable 'x'"]}
        found = [finding("a.py", "unused variable 'x'", 40)]
        assert compare(found, baseline) == ([], [])

    def test_should_count_repeated_findings(self) -> None:
        baseline = {"a.py": ["unused variable 'x'"]}
        found = [
            finding("a.py", "unused variable 'x'", 1),
            finding("a.py", "unused variable 'x'", 2),
        ]
        assert compare(found, baseline) == ([found[1]], [])

    def test_should_report_gone_entries(self) -> None:
        baseline = {"a.py": ["unused variable 'x'", "unused variable 'y'"]}
        found = [finding("a.py", "unused variable 'x'")]
        assert compare(found, baseline) == ([], ["a.py: unused variable 'y'"])


class TestToBaseline:
    def test_should_group_sorted_messages_by_path(self) -> None:
        found = [finding("b.py", "m"), finding("a.py", "z"), finding("a.py", "k")]
        assert to_baseline(found) == {"a.py": ["k", "z"], "b.py": ["m"]}


class Repo:
    """A repository with a fake `uvx` that prints `vulture.out` and exits with the code
    in `vulture.code`."""

    def __init__(self, root: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        self.root = root
        bin_dir = root / "bin"
        bin_dir.mkdir()
        uvx = bin_dir / "uvx"
        uvx.write_text(FAKE_UVX)
        uvx.chmod(0o755)
        (root / ".github").mkdir()
        (root / "scripts").mkdir()
        (root / "pyproject.toml").write_text(
            '[tool.uv.workspace]\nmembers = ["x/py", "scripts"]\n'
        )
        self.vulture(OUTPUT, 3)
        monkeypatch.setenv("PATH", f"{bin_dir}:/usr/bin:/bin")
        monkeypatch.setattr(
            check_dead_code_py, "__file__", str(root / "scripts" / "check.py")
        )

    def vulture(self, output: str, code: int) -> None:
        (self.root / "vulture.out").write_text(output)
        (self.root / "vulture.code").write_text(str(code))

    @property
    def baseline(self) -> Path:
        return self.root / ".github" / "dead-code-py.json"


def run(monkeypatch: pytest.MonkeyPatch, *args: str) -> None:
    monkeypatch.setattr(sys, "argv", ["check_dead_code_py.py", *args])
    main()


class TestMain:
    def test_should_run_vulture_over_the_workspace_and_write_the_findings(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        run(monkeypatch, "--write")
        assert json.loads(repo.baseline.read_text()) == {
            "x/py/a.py": ["unused variable 'arg'"]
        }
        assert (tmp_path / "args.txt").read_text() == (
            "vulture@2.16 scripts x/py --min-confidence 80 "
            "--exclude .venv,node_modules,build\n"
        )

    def test_should_pass_when_the_baseline_lists_every_finding(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.baseline.write_text(json.dumps({"x/py/a.py": ["unused variable 'arg'"]}))
        run(monkeypatch)

    def test_should_fail_on_new_and_stale_entries(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.baseline.write_text(json.dumps({"x/py/b.py": ["unused import 'os'"]}))
        with pytest.raises(SystemExit) as raised:
            run(monkeypatch)
        assert raised.value.code == 1
        assert capsys.readouterr().out.splitlines() == [
            "x/py/a.py:4: unused variable 'arg'",
            ".github/dead-code-py.json: x/py/b.py: unused import 'os' is gone; "
            "remove it",
        ]

    def test_should_fail_when_vulture_fails(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        repo = Repo(tmp_path, monkeypatch)
        repo.vulture("", 1)
        with pytest.raises(SystemExit) as raised:
            run(monkeypatch)
        assert raised.value.code == "vulture failed\n"
