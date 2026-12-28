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
from scripts_common import write_files

from check_test_briefs_cpp import check, check_text, main

GOOD = "/// @brief it should add two numbers.\nTEST(Math, Add) {}\n"


def git_repo(root: Path, files: dict[str, str]) -> Path:
    write_files(root, files)
    subprocess.run(["git", "init", "-q"], cwd=root, check=True)
    subprocess.run(["git", "add", "."], cwd=root, check=True)
    return root


class TestCheckText:
    """Tests which tests in a file the check reports."""

    @pytest.mark.parametrize(
        "text",
        [
            GOOD,
            "/// @brief it should add.\nTEST_F(Math, Add) {}\n",
            "/// @brief it should add.\nTEST_P(Math, Add) {}\n",
            "/// @brief it should add.\nTYPED_TEST(Math, Add) {}\n",
            "/// @brief it should add two numbers that a long brief names on\n"
            "/// its second line.\nTEST(Math, Add) {}\n",
            "// NOLINTNEXTLINE(readability-function-size): the table is long.\n"
            "/// @brief it should add.\nTEST(Math, Add) {}\n",
            "/// @brief it should add.\n// NOLINTNEXTLINE(misc): reason.\n"
            "TEST(Math, Add) {}\n",
            "#define TEST_CASE(x) x\nint TESTS = 1;\n",
        ],
    )
    def test_should_accept_a_test_with_an_it_should_brief(self, text: str) -> None:
        assert check_text(text) == []

    @pytest.mark.parametrize(
        "text",
        [
            "TEST(Math, Add) {}\n",
            "/// @brief adds two numbers.\nTEST(Math, Add) {}\n",
            "/// @brief It should add.\nTEST(Math, Add) {}\n",
            "/// it should add.\nTEST(Math, Add) {}\n",
            "// @brief it should add.\nTEST(Math, Add) {}\n",
            "/// @brief it should add.\n\nTEST(Math, Add) {}\n",
            "/// @brief\nTEST(Math, Add) {}\n",
        ],
    )
    def test_should_report_a_test_without_an_it_should_brief(self, text: str) -> None:
        assert check_text(text) == [(text.count("\n"), "Math.Add")]

    def test_should_report_each_test_with_its_line(self) -> None:
        text = GOOD + "TEST(Math, Sub) {}\n" + GOOD + "TEST_F(Math, Mul) {}\n"
        assert check_text(text) == [(3, "Math.Sub"), (6, "Math.Mul")]


class TestCheck:
    """Tests which files the check reads."""

    def test_should_read_only_test_files(self, tmp_path: Path) -> None:
        bad = "TEST(Math, Add) {}\n"
        root = git_repo(
            tmp_path,
            {
                "x/cpp/math_test.cpp": bad,
                "x/cpp/math_tests.cpp": bad,
                "x/cpp/math.cpp": bad,
                "x/cpp/math_test.h": bad,
                "vendor/soem/a_test.cpp": bad,
            },
        )
        assert check(root, ["."]) == [
            'x/cpp/math_test.cpp:1: Math.Add has no "/// @brief it should ..." '
            "comment above it.",
            'x/cpp/math_tests.cpp:1: Math.Add has no "/// @brief it should ..." '
            "comment above it.",
        ]

    def test_should_read_only_the_given_paths(self, tmp_path: Path) -> None:
        bad = "TEST(Math, Add) {}\n"
        root = git_repo(tmp_path, {"x/cpp/a_test.cpp": bad, "driver/b_test.cpp": bad})
        assert [f.split(":")[0] for f in check(root, ["driver"])] == [
            "driver/b_test.cpp"
        ]

    def test_should_skip_untracked_files(self, tmp_path: Path) -> None:
        root = git_repo(tmp_path, {"x/cpp/a_test.cpp": GOOD})
        write_files(root, {"x/cpp/b_test.cpp": "TEST(Math, Add) {}\n"})
        assert check(root, ["."]) == []


class TestMain:
    """Tests the exit code and the output of the check."""

    def test_should_fail_and_name_each_test(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        root = git_repo(tmp_path, {"x/cpp/a_test.cpp": "TEST(Math, Add) {}\n"})
        assert main([], root) == 1
        out = capsys.readouterr()
        assert "x/cpp/a_test.cpp:1: Math.Add" in out.out
        assert "1 tests without an it-should brief." in out.err

    def test_should_pass_when_each_test_has_a_brief(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        root = git_repo(tmp_path, {"x/cpp/a_test.cpp": GOOD})
        assert main([], root) == 0
        assert capsys.readouterr().out == ""
