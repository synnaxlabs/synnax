#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path

import pytest

import lint_inputs_moved
from lint_inputs_moved import (
    Api,
    changed,
    is_lint_input,
    merge_base,
    moved,
    pr_number,
)

HEAD_REF = "gh-readonly-queue/main/pr-10531-0123abcd"


class FakeApi:
    """Answers the pull request and compare calls, and records each endpoint."""

    def __init__(self, head: str = "head", base: str = "mb") -> None:
        self.head = head
        self.base = base
        self.calls: list[str] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args[0])
        return (self.head if "/pulls/" in args[0] else self.base) + "\n"


def failing_api(*args: str) -> str:
    raise subprocess.CalledProcessError(1, ["gh", "api", *args])


class TestIsLintInput:
    """Tests matching one path."""

    @pytest.mark.parametrize(
        "path",
        [
            ".golangci.yaml",
            "core/.golangci.yml",
            "core/.custom-gcl.yaml",
            ".clang-tidy",
            "driver/.clang-tidy",
            "cesium/go.mod",
            ".github/workflows/test.go.yaml",
            ".github/workflows/test.cpp.yaml",
            "MODULE.bazel",
            ".bazelrc",
            "BUILD.bazel",
            "scripts/clang_tidy_wrapper.sh",
            "x/go/analyzers/must/must.go",
            "x/go/ginkgosuite/ginkgosuite.go",
            "x/go/cmd/ginkgosuite/main.go",
        ],
    )
    def test_should_match_a_lint_input(self, path: str) -> None:
        assert is_lint_input(path)

    @pytest.mark.parametrize(
        "path",
        [
            "core/pkg/channel/channel.go",
            "cesium/go.sum",
            "driver/BUILD.bazel",
            "x/go/set/set.go",
            ".github/workflows/ci.yaml",
        ],
    )
    def test_should_not_match_other_files(self, path: str) -> None:
        assert not is_lint_input(path)


class TestPRNumber:
    """Tests reading the pull request from a merge group branch."""

    def test_should_read_the_number(self) -> None:
        assert pr_number(HEAD_REF) == 10531

    def test_should_reject_another_branch(self) -> None:
        with pytest.raises(ValueError, match="no pull request"):
            pr_number("refs/heads/main")


class TestMergeBase:
    """Tests finding the merge base through the API."""

    def test_should_compare_the_base_with_the_pull_request_head(self) -> None:
        api = FakeApi()
        assert merge_base(api, "o/r", 7, "base") == "mb"
        assert api.calls == [
            "repos/o/r/pulls/7",
            "repos/o/r/compare/base...head?per_page=1",
        ]

    def test_should_reject_an_empty_merge_base(self) -> None:
        with pytest.raises(ValueError, match="no merge base"):
            merge_base(FakeApi(base=""), "o/r", 7, "base")


class TestMoved:
    """Tests deciding whether the merge queue lints."""

    def test_should_be_true_when_a_lint_input_changed(self) -> None:
        calls: list[tuple[str, str]] = []

        def diff(base: str, head: str) -> list[str]:
            calls.append((base, head))
            return ["core/a.go", ".golangci.yaml"]

        assert moved(FakeApi(), "o/r", HEAD_REF, "base", "parent", diff)
        assert calls == [("mb", "parent")]

    def test_should_be_false_when_no_lint_input_changed(self) -> None:
        assert not moved(
            FakeApi(), "o/r", HEAD_REF, "base", "parent", lambda b, h: ["core/a.go"]
        )

    def test_should_be_false_for_an_empty_diff(self) -> None:
        assert not moved(FakeApi(), "o/r", HEAD_REF, "base", "parent", lambda b, h: [])

    def test_should_be_true_when_the_api_fails(self) -> None:
        api: Api = failing_api
        assert moved(api, "o/r", HEAD_REF, "base", "parent", lambda b, h: [])

    def test_should_be_true_for_a_branch_with_no_pull_request(self) -> None:
        assert moved(FakeApi(), "o/r", "main", "base", "parent", lambda b, h: [])

    def test_should_be_true_when_the_diff_fails(self) -> None:
        def diff(base: str, head: str) -> list[str]:
            raise subprocess.CalledProcessError(128, ["git", "fetch"])

        assert moved(FakeApi(), "o/r", HEAD_REF, "base", "parent", diff)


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
        git("commit", "-qm", "base")
        base = git("rev-parse", "HEAD")
        (tmp_path / ".golangci.yaml").write_text("version: 2\n")
        git("add", ".")
        git("commit", "-qm", "lint")
        head = git("rev-parse", "HEAD")
        monkeypatch.chdir(tmp_path)
        assert changed(base, head) == [".golangci.yaml"]


class TestMain:
    """Tests the command line entry."""

    def test_should_print_true_when_the_api_fails(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        monkeypatch.setenv("GITHUB_REPOSITORY", "o/r")
        monkeypatch.setattr(lint_inputs_moved, "_gh_api", failing_api)
        lint_inputs_moved.main(["lint_inputs_moved.py", HEAD_REF, "base", "parent"])
        assert capsys.readouterr().out == "true\n"

    def test_should_call_the_api_through_gh_api_sh(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        calls: list[list[str]] = []

        def run(args: list[str], **kwargs: object) -> subprocess.CompletedProcess[str]:
            calls.append(args)
            return subprocess.CompletedProcess(args, 0, stdout="sha\n")

        monkeypatch.setattr(subprocess, "run", run)
        assert lint_inputs_moved._gh_api("repos/o/r/pulls/1") == "sha\n"
        assert calls[0][0].endswith("gh_api.sh")
        assert calls[0][1:] == ["repos/o/r/pulls/1"]
