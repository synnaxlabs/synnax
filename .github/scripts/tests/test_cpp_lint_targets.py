#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import subprocess
from pathlib import Path
from typing import Any

import pytest
import yaml
from scripts_common import git as run, init_repo

import cpp_lint_targets
from cpp_lint_targets import Target, parse, select
from lint_inputs_moved import INPUTS
from since_green import matches, patterns

ROOT = Path(__file__).parents[3]
PATTERNS = ["//driver/...", "//tools/gen:gen_test"]
TARGETS = [
    Target(
        "//driver/can:can", "driver/can", {"driver/can/can.cpp", "driver/can/can.h"}
    ),
    Target("//driver/can:can_test", "driver/can", {"driver/can/can_test.cpp"}),
    Target("//driver/can:bench", "driver/can", {"driver/can/bench.cpp"}, linted=False),
    Target("//driver/ni:ni", "driver/ni", {"driver/ni/ni.cpp", "driver/ni/shared.h"}),
    Target("//driver/ni:mock", "driver/ni", {"driver/ni/shared.h"}),
    Target(
        "//tools/gen:gen_test",
        "tools/gen",
        {"tools/gen/gen_test.cpp"},
    ),
]


def pick(*changed: str, deleted: tuple[str, ...] = ()) -> list[str]:
    return select(
        [*changed, *deleted], PATTERNS, lambda p: TARGETS, lambda p: p not in deleted
    )


def submodules() -> list[str]:
    """Returns the submodule paths in the .gitmodules of this repository."""
    out = run(ROOT, "config", "-f", ".gitmodules", "--get-regexp", r"\.path$")
    paths = [line.split(" ", 1)[1] for line in out.splitlines()]
    assert paths
    return paths


def starts(key: str, path: str) -> bool:
    """Returns True if a change to path sets the filter key of the change map."""
    filters = yaml.safe_load((ROOT / ".github" / "filters.yaml").read_text())
    return any(matches(path, p) for p in patterns(filters[key]))


def rule(name: str, kind: str = "cc_library", **lists: list[str]) -> str:
    attributes: list[dict[str, Any]] = [
        {"name": k, "type": "LABEL_LIST", "stringListValue": v}
        for k, v in lists.items()
    ]
    # Bazel leaves the value out of an empty list.
    attributes.append({"name": "data", "type": "LABEL_LIST"})
    return json.dumps(
        {
            "type": "RULE",
            "rule": {"name": name, "ruleClass": kind, "attribute": attributes},
        }
    )


class TestSelect:
    """Tests choosing the targets for a change."""

    def test_should_pick_the_target_of_a_source(self) -> None:
        assert pick("driver/can/can.cpp") == ["//driver/can:can"]

    def test_should_pick_only_the_owner_of_a_header(self) -> None:
        assert pick("driver/can/can.h") == ["//driver/can:can"]

    def test_should_pick_every_target_that_lists_a_file(self) -> None:
        assert pick("driver/ni/shared.h") == ["//driver/ni:mock", "//driver/ni:ni"]

    def test_should_pick_the_package_of_a_build_file(self) -> None:
        got = pick("driver/can/BUILD.bazel")
        assert got == ["//driver/can:can", "//driver/can:can_test"]

    @pytest.mark.parametrize(
        "path",
        [
            ".clang-tidy",
            ".bazelrc",
            ".bazelversion",
            "BUILD.bazel",
            "MODULE.bazel",
            "MODULE.bazel.lock",
            "scripts/clang_tidy_wrapper.sh",
            ".github/workflows/test.cpp.yaml",
            ".github/scripts/cpp_lint_targets.py",
            ".github/workflows/ci.yaml",
            "driver/defs.bzl",
            "vendor/registry/modules/grpc/1.0/MODULE.bazel",
        ],
    )
    def test_should_lint_all_for_a_lint_input(
        self, path: str, capsys: pytest.CaptureFixture[str]
    ) -> None:
        assert pick("driver/can/can.cpp", path) == PATTERNS
        assert f"Full lint: {path}" in capsys.readouterr().err

    @pytest.mark.parametrize("path", ["core/go.mod", "x/go/analyzers/must/must.go"])
    def test_should_not_lint_all_for_a_go_lint_input(self, path: str) -> None:
        assert pick("driver/can/can.cpp", path) == ["//driver/can:can"]

    def test_should_lint_all_for_a_moved_submodule(self) -> None:
        for path in submodules():
            # git lists a submodule as one path, which is a directory on disk.
            assert pick(deleted=(path,)) == PATTERNS

    def test_should_lint_all_for_a_deleted_lint_input(self) -> None:
        assert pick(deleted=("driver/.clang-tidy",)) == PATTERNS

    def test_should_lint_all_and_warn_for_a_file_with_no_owner(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        assert pick("driver/can/can.cpp", "driver/can/lost.cpp") == PATTERNS
        err = capsys.readouterr().err
        assert "::warning::Full lint" in err
        assert "driver/can/lost.cpp" in err

    def test_should_ignore_a_deleted_file(self) -> None:
        assert pick(deleted=("driver/can/old.cpp", "driver/old/BUILD.bazel")) == []

    def test_should_pick_the_new_name_of_a_renamed_file(self) -> None:
        got = pick("driver/can/can.cpp", deleted=("driver/can/old.cpp",))
        assert got == ["//driver/can:can"]

    @pytest.mark.parametrize("name", ["gen_test.cpp", "BUILD.bazel"])
    def test_should_pick_a_target_that_a_pattern_names(self, name: str) -> None:
        got = pick(f"tools/gen/{name}")
        assert got == ["//tools/gen:gen_test"]

    def test_should_ignore_the_other_files_next_to_a_named_target(self) -> None:
        assert pick("tools/gen/other.cpp") == []

    def test_should_leave_files_outside_the_patterns_to_their_job(self) -> None:
        assert pick("x/cpp/telem/telem.h", "driver_tools/a.cpp") == []

    def test_should_say_so_without_a_query_when_nothing_needs_lint(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        def fail(patterns: list[str]) -> list[Target]:
            raise AssertionError("ran a query")

        paths = ["driver/README.md", "core/a.go"]
        assert select(paths, PATTERNS, fail, lambda p: True) == []
        assert "Nothing to lint" in capsys.readouterr().err

    def test_should_name_a_target_that_no_lint_reads(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        assert pick("driver/can/bench.cpp") == []
        err = capsys.readouterr().err
        assert "Skipped //driver/can:bench" in err
        assert "Nothing to lint" in err


class TestChangeMap:
    """Tests that a change to a lint input starts the lint jobs."""

    @pytest.mark.parametrize("path", [*INPUTS["cpp"].names, *INPUTS["cpp"].paths])
    def test_should_start_every_lint_job_for_a_lint_input(self, path: str) -> None:
        assert starts("cpp", path)

    @pytest.mark.parametrize(
        "path", ["patches/grpc.patch", "vendor/registry/modules/grpc/metadata.json"]
    )
    def test_should_start_every_lint_job_for_a_patched_module(self, path: str) -> None:
        assert starts("cpp", path)

    def test_should_start_the_driver_lint_for_a_submodule(self) -> None:
        for path in submodules():
            assert starts("driver", path)


class TestParse:
    """Tests reading the query output."""

    def test_should_read_the_files_of_a_cc_target(self) -> None:
        line = rule(
            "//driver/can:can",
            srcs=["//driver/can:can.cpp", "@external//:gen.cpp"],
            hdrs=["//driver/can:sub/can.h"],
            textual_hdrs=["//driver/can:table.inc"],
        )
        files = {"driver/can/can.cpp", "driver/can/sub/can.h", "driver/can/table.inc"}
        assert parse([line]) == [Target("//driver/can:can", "driver/can", files)]

    @pytest.mark.parametrize("tag", ["manual", "no-clang-tidy"])
    def test_should_mark_a_target_that_no_lint_reads(self, tag: str) -> None:
        assert not parse([rule("//driver:a", tags=[tag])])[0].linted

    def test_should_leave_out_other_rules(self) -> None:
        source = json.dumps({"type": "SOURCE_FILE", "sourceFile": {"name": "//a:b"}})
        assert parse([rule("//driver:gen", "genrule"), source]) == []


class TestMain:
    """Tests the command with a real repository and a fake Bazel."""

    @pytest.fixture
    def base(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> str:
        """The commit before a change to driver/can/can.cpp, in the working directory's
        repository. A fake bazel on the path answers the query."""
        repo = tmp_path / "repo"
        (repo / "driver" / "can").mkdir(parents=True)
        init_repo(repo)
        run(repo, "remote", "add", "origin", str(repo))
        source = repo / "driver" / "can" / "can.cpp"
        source.write_text("int a;\n")
        run(repo, "add", ".")
        run(repo, "commit", "-qm", "base")
        base = run(repo, "rev-parse", "HEAD")
        source.write_text("int b;\n")
        run(repo, "commit", "-qam", "head")
        bin_dir = tmp_path / "bin"
        bin_dir.mkdir()
        out = tmp_path / "out.json"
        out.write_text(rule("//driver/can:can", srcs=["//driver/can:can.cpp"]) + "\n")
        bazel = bin_dir / "bazel"
        bazel.write_text(
            f'#!/bin/sh\necho "$@" > "$0.args"\n[ -f "{out}" ] || exit 7\ncat "{out}"\n'
        )
        bazel.chmod(0o755)
        monkeypatch.setenv("PATH", str(bin_dir), prepend=":")
        monkeypatch.chdir(repo)
        return base

    def test_should_print_the_owner(
        self, base: str, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        cpp_lint_targets.main(["cpp_lint_targets.py", base, *PATTERNS])
        assert capsys.readouterr().out == "//driver/can:can\n"
        args = (tmp_path / "bin" / "bazel.args").read_text()
        assert args.endswith("//driver/... + //tools/gen:gen_test\n")

    def test_should_fail_when_the_query_fails(self, base: str, tmp_path: Path) -> None:
        (tmp_path / "out.json").unlink()
        with pytest.raises(subprocess.CalledProcessError):
            cpp_lint_targets.main(["cpp_lint_targets.py", base, *PATTERNS])
