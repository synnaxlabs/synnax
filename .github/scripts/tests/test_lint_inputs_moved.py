#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess

import pytest

import gh
import lint_inputs_moved
from lint_inputs_moved import (
    INPUTS,
    Api,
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


class TestInputs:
    """Tests matching one path."""

    @pytest.mark.parametrize(
        ("lang", "path"),
        [
            ("go", ".golangci.yaml"),
            ("go", "core/.golangci.yml"),
            ("go", "core/.custom-gcl.yaml"),
            ("go", "cesium/go.mod"),
            ("go", ".github/workflows/test.go.yaml"),
            ("go", "x/go/analyzers/must/must.go"),
            ("go", "x/go/ginkgosuite/ginkgosuite.go"),
            ("go", "x/go/cmd/ginkgosuite/main.go"),
            ("cpp", ".clang-tidy"),
            ("cpp", "driver/.clang-tidy"),
            ("cpp", ".github/workflows/test.cpp.yaml"),
            ("cpp", "MODULE.bazel"),
            ("cpp", ".bazelrc"),
            ("cpp", "BUILD.bazel"),
            ("cpp", "scripts/clang_tidy_wrapper.sh"),
            ("cpp", ".github/scripts/cpp_lint_targets.py"),
            ("cpp", ".github/scripts/git.py"),
            ("cpp", ".github/scripts/lint_inputs_moved.py"),
            ("cpp", ".bazelignore"),
            ("cpp", ".bazelversion"),
            ("cpp", ".gitmodules"),
            ("cpp", "MODULE.bazel.lock"),
            ("cpp", "patches/grpc-openssl-group-name.patch"),
            ("cpp", "vendor/open62541/open62541"),
            ("cpp", "vendor/open62541/patch.py"),
        ],
    )
    def test_should_match_an_input_of_one_language(self, lang: str, path: str) -> None:
        assert [name for name, i in INPUTS.items() if i.match(path)] == [lang]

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
        assert not any(i.match(path) for i in INPUTS.values())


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


BOTH = {"go": True, "cpp": True}
NEITHER = {"go": False, "cpp": False}


class TestMoved:
    """Tests deciding which languages the merge queue lints."""

    @pytest.mark.parametrize(
        ("paths", "want"),
        [
            (["core/a.go", "core/go.mod"], {"go": True, "cpp": False}),
            (["core/a.go", ".bazelrc"], {"go": False, "cpp": True}),
            (["core/go.mod", ".bazelrc"], BOTH),
            (["core/a.go"], NEITHER),
            ([], NEITHER),
        ],
    )
    def test_should_report_each_language(
        self, paths: list[str], want: dict[str, bool]
    ) -> None:
        calls: list[tuple[str, str]] = []

        def diff(base: str, head: str) -> list[str]:
            calls.append((base, head))
            return paths

        assert moved(FakeApi(), "o/r", HEAD_REF, "base", "parent", diff) == want
        assert calls == [("mb", "parent")]

    def test_should_lint_both_when_the_api_fails(self) -> None:
        api: Api = failing_api
        assert moved(api, "o/r", HEAD_REF, "base", "parent", lambda b, h: []) == BOTH

    def test_should_lint_both_for_a_branch_with_no_pull_request(self) -> None:
        got = moved(FakeApi(), "o/r", "main", "base", "parent", lambda b, h: [])
        assert got == BOTH

    def test_should_lint_both_when_the_diff_fails(self) -> None:
        def diff(base: str, head: str) -> list[str]:
            raise subprocess.CalledProcessError(128, ["git", "fetch"])

        assert moved(FakeApi(), "o/r", HEAD_REF, "base", "parent", diff) == BOTH


class TestMain:
    """Tests the command line entry."""

    def test_should_print_true_when_the_api_fails(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        monkeypatch.setenv("GITHUB_REPOSITORY", "o/r")
        monkeypatch.setattr(gh, "api", failing_api)
        lint_inputs_moved.main(["lint_inputs_moved.py", HEAD_REF, "base", "parent"])
        assert capsys.readouterr().out == "go=true\ncpp=true\n"
