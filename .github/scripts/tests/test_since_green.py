#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
import json
import subprocess
import sys
from pathlib import Path
from typing import Any

import pytest
import yaml

import since_green
from since_green import (
    HEAD,
    NEWEST,
    changed,
    green_head,
    matches,
    narrow,
    outputs,
    patterns,
    record,
)

SCRIPTS = Path(__file__).resolve().parents[1]
FILTERS: dict[str, Any] = {
    "core": ["core/**", ["x/go/**", "go.work"]],
    "lint_integration": ["integration/**"],
    "py": ["**/*.py"],
}
PATHS = {"core": "true", "lint_integration": "true", "py": "true"}
NAME = "green-7-main"


class FakeApi:
    """Answers the artifact listing with a head, and records each call."""

    def __init__(self, head: str = "abc") -> None:
        self.head = head
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args)
        return self.head + "\n"


def failing_api(*args: str) -> str:
    raise subprocess.CalledProcessError(1, ["gh", "api", *args])


def no_diff(base: str, head: str) -> list[str]:
    raise AssertionError("the diff must not run")


class TestMatches:
    """Tests matching one path against one change map pattern."""

    @pytest.mark.parametrize(
        ("path", "pattern"),
        [
            ("go.work", "go.work"),
            ("integration/tests/arc/boolean.py", "integration/**"),
            ("integration/tests/arc/boolean.py", "**/*.py"),
            ("setup.py", "**/*.py"),
            ("core/.golangci.yaml", "**/.golangci.yaml"),
            ("client/py/synnax/a/b.py", "client/py/**/*.py"),
            (".github/workflows/test.go.yaml", ".github/workflows/test.*.yaml"),
            ("gorp/a/b.go", "gorp/**/!(*_test).go"),
            ("gorp/a.go", "gorp/**/!(*_test).go"),
            ("a_testing.go", "!(*_test).go"),
        ],
    )
    def test_should_match_as_paths_filter_does(self, path: str, pattern: str) -> None:
        assert matches(path, pattern)

    @pytest.mark.parametrize(
        ("path", "pattern"),
        [
            ("core/go.work", "go.work"),
            ("integrations/a.py", "integration/**"),
            ("integration/a.pyc", "**/*.py"),
            ("core/a/b.go", "core/*.go"),
            ("gorp/a/b_test.go", "gorp/**/!(*_test).go"),
            ("gorp/a/b.py", "gorp/**/!(*_test).go"),
            ("core/a/b.go", "gorp/**/!(*_test).go"),
        ],
    )
    def test_should_not_match_other_paths(self, path: str, pattern: str) -> None:
        assert not matches(path, pattern)

    @pytest.mark.parametrize(
        "pattern",
        ["!core/**", "a.{ts,tsx}", "a?.py", "[ab].py", "!(a)/b.py", "!(a|b).py"],
    )
    def test_should_reject_other_glob_syntax(self, pattern: str) -> None:
        with pytest.raises(ValueError, match="no rule to match"):
            matches("a.py", pattern)

    def test_should_read_every_pattern_of_the_change_map(self) -> None:
        filters = yaml.safe_load((SCRIPTS.parent / "filters.yaml").read_text())
        assert not {"green", "reuse"} & set(filters)
        for value in filters.values():
            for pattern in patterns(value):
                matches("integration/a.py", pattern)

    def test_should_run_the_ci_scripts_specs_on_an_edit_to_the_change_map(
        self,
    ) -> None:
        filters = yaml.safe_load((SCRIPTS.parent / "filters.yaml").read_text())
        ci_scripts = patterns(filters["ci_scripts"])
        assert any(matches(".github/filters.yaml", p) for p in ci_scripts)


class TestPatterns:
    """Tests reading the paths of one filter."""

    def test_should_flatten_the_lists_that_aliases_make(self) -> None:
        assert patterns(FILTERS["core"]) == ["core/**", "x/go/**", "go.work"]


class TestRecord:
    """Tests naming the record of a green run."""

    def test_should_name_the_pull_request_and_the_base(self) -> None:
        assert record("7", "main") == NAME

    def test_should_replace_the_slash_of_a_base(self) -> None:
        assert record("7", "release/0.62") == "green-7-release~0.62"


class TestGreenHead:
    """Tests finding the head of the last green run."""

    def test_should_ask_for_the_newest_record_of_the_name(self) -> None:
        api = FakeApi()
        assert green_head(api, "o/r", "green-7-release~0.62") == "abc"
        assert api.calls == [
            (
                "repos/o/r/actions/artifacts?name=green-7-release~0.62&per_page=100",
                "--jq",
                NEWEST,
            )
        ]

    def test_should_return_no_text_with_no_record(self) -> None:
        assert green_head(FakeApi(head=""), "o/r", NAME) == ""


class TestNarrow:
    """Tests leaving out the filters that no changed file matches."""

    def test_should_keep_a_filter_that_a_file_matches(self) -> None:
        assert narrow(PATHS, FILTERS, ["integration/a.py"]) == {
            "core": "false",
            "lint_integration": "true",
            "py": "true",
        }

    def test_should_not_set_a_filter_that_the_pull_request_did_not(self) -> None:
        paths = {**PATHS, "py": "false"}
        assert narrow(paths, FILTERS, ["integration/a.py"])["py"] == "false"


class TestOutputs:
    """Tests deciding the output of each filter."""

    def test_should_keep_the_filters_with_no_record_name(self) -> None:
        api = FakeApi()
        assert outputs(api, "o/r", "", PATHS, FILTERS, no_diff) == (PATHS, False)
        assert api.calls == []

    def test_should_keep_the_filters_with_no_green_run(self) -> None:
        assert outputs(FakeApi(head=""), "o/r", NAME, PATHS, FILTERS, no_diff) == (
            PATHS,
            False,
        )

    def test_should_narrow_when_only_integration_changed(self) -> None:
        calls: list[tuple[str, str]] = []

        def diff(base: str, head: str) -> list[str]:
            calls.append((base, head))
            return ["integration/a.py", "integration/b.json"]

        assert outputs(FakeApi(), "o/r", NAME, PATHS, FILTERS, diff) == (
            {"core": "false", "lint_integration": "true", "py": "true"},
            True,
        )
        assert calls == [("abc", HEAD)]

    def test_should_keep_the_filters_when_another_file_changed(self) -> None:
        def diff(base: str, head: str) -> list[str]:
            return ["integration/a.py", "core/a.go"]

        assert outputs(FakeApi(), "o/r", NAME, PATHS, FILTERS, diff) == (PATHS, False)

    def test_should_keep_the_filters_for_an_empty_diff(self) -> None:
        assert outputs(FakeApi(), "o/r", NAME, PATHS, FILTERS, lambda b, h: []) == (
            PATHS,
            False,
        )

    def test_should_keep_the_filters_when_the_api_fails(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        assert outputs(failing_api, "o/r", NAME, PATHS, FILTERS, no_diff) == (
            PATHS,
            False,
        )
        assert "::warning::Cannot read the last green run" in capsys.readouterr().err

    def test_should_keep_the_filters_when_the_diff_fails(self) -> None:
        def diff(base: str, head: str) -> list[str]:
            raise subprocess.CalledProcessError(128, ["git", "fetch"])

        assert outputs(FakeApi(), "o/r", NAME, PATHS, FILTERS, diff) == (PATHS, False)

    def test_should_keep_the_filters_for_a_pattern_it_cannot_match(self) -> None:
        filters = {**FILTERS, "odd": ["a.{ts,tsx}"]}
        paths = {**PATHS, "odd": "true"}
        out = outputs(
            FakeApi(), "o/r", NAME, paths, filters, lambda b, h: ["integration/a.py"]
        )
        assert out == (paths, False)

    def test_should_set_a_filter_with_no_output_false(self) -> None:
        out, _ = outputs(FakeApi(), "o/r", "", {}, FILTERS, no_diff)
        assert out == dict.fromkeys(FILTERS, "false")

    def test_should_say_why_jobs_do_not_run(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        outputs(FakeApi(), "o/r", NAME, PATHS, FILTERS, lambda b, h: ["integration/a"])
        assert "::notice::Only integration/ changed" in capsys.readouterr().err


class TestChanged:
    """Tests listing the changed files of a real repository."""

    def test_should_list_the_files_between_two_commits(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        def git(*args: str) -> str:
            return subprocess.run(
                ["git", "-c", "user.name=t", "-c", "user.email=t@t", *args],
                cwd=tmp_path,
                capture_output=True,
                text=True,
                check=True,
            ).stdout.strip()

        git("init", "-q")
        git("remote", "add", "origin", str(tmp_path))
        (tmp_path / "a.go").write_text("package a\n")
        git("add", ".")
        git("commit", "-qm", "green")
        base = git("rev-parse", "HEAD")
        (tmp_path / "integration").mkdir()
        (tmp_path / "integration" / "a.py").write_text("x = 1\n")
        git("add", ".")
        git("commit", "-qm", "push")
        head = git("rev-parse", "HEAD")
        monkeypatch.chdir(tmp_path)
        assert changed(base, head) == ["integration/a.py"]


class TestMain:
    """Tests the command line entry."""

    @pytest.fixture(autouse=True)
    def _setup(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        (tmp_path / ".github").mkdir()
        (tmp_path / ".github" / "filters.yaml").write_text(yaml.safe_dump(FILTERS))
        monkeypatch.chdir(tmp_path)
        monkeypatch.setenv("GITHUB_REPOSITORY", "o/r")
        monkeypatch.setattr(sys, "stdin", io.StringIO(json.dumps(PATHS)))
        monkeypatch.setattr(since_green, "_gh_api", FakeApi(head=""))

    def test_should_print_each_filter_and_the_record_name(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        since_green.main(["since_green.py", "7", "main", "o/r"])
        assert capsys.readouterr().out.splitlines() == [
            "core=true",
            "lint_integration=true",
            "py=true",
            "green=green-7-main",
            "reuse=false",
        ]

    def test_should_print_that_the_green_run_is_reused(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        monkeypatch.setattr(since_green, "_gh_api", FakeApi())
        monkeypatch.setattr(since_green, "changed", lambda b, h: ["integration/a.py"])
        since_green.main(["since_green.py", "7", "main", "o/r"])
        assert capsys.readouterr().out.splitlines() == [
            "core=false",
            "lint_integration=true",
            "py=true",
            "green=green-7-main",
            "reuse=true",
        ]

    @pytest.mark.parametrize(
        "argv", [["7", "main", "fork/r"], ["", "", ""]], ids=["fork", "no pull request"]
    )
    def test_should_print_no_record_name(
        self, argv: list[str], capsys: pytest.CaptureFixture[str]
    ) -> None:
        since_green.main(["since_green.py", *argv])
        assert capsys.readouterr().out.splitlines()[-2:] == ["green=", "reuse=false"]

    def test_should_call_the_api_through_gh_api_sh(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.undo()
        calls: list[list[str]] = []

        def run(args: list[str], **kwargs: object) -> subprocess.CompletedProcess[str]:
            calls.append(args)
            return subprocess.CompletedProcess(args, 0, stdout="sha\n")

        monkeypatch.setattr(subprocess, "run", run)
        assert since_green._gh_api("repos/o/r/pulls/1") == "sha\n"
        assert calls[0][0].endswith("gh_api.sh")
        assert calls[0][1:] == ["repos/o/r/pulls/1"]
