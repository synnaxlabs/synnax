#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import shutil
import subprocess
import sys
from pathlib import Path

import pytest
from scripts_common import read_lines, stub_env, write_stubs

from check_spelling import check, cspell, main


def git(*args: str) -> str:
    return subprocess.run(
        ["git", "-c", "user.name=t", "-c", "user.email=t@example.com", *args],
        capture_output=True,
        text=True,
        check=True,
    ).stdout.strip()


def commit() -> str:
    git("add", "-A")
    git("commit", "-q", "-m", "change")
    return git("rev-parse", "HEAD")


@pytest.fixture
def base(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> str:
    """Moves to a new repository with one file, and returns its commit."""
    monkeypatch.chdir(tmp_path)
    git("init", "-q")
    Path("a.md").write_text("one\nbad old\nthree\n")
    return commit()


def lint(paths: list[str]) -> subprocess.CompletedProcess[str]:
    """Reports each line that starts with bad, in the format of CSpell."""
    issues = [
        f"{path}:{number}:1 - Unknown word ({line})"
        for path in paths
        for number, line in enumerate(Path(path).read_text().splitlines(), 1)
        if line.startswith("bad")
    ]
    return subprocess.CompletedProcess([], 1 if issues else 0, "\n".join(issues))


def test_reports_a_word_on_an_added_line(base: str) -> None:
    """It should report an unknown word on a line that the change adds."""
    Path("a.md").write_text("one\nbad old\nthree\ntwo\nbad new\n")
    commit()
    assert check(base, lint) == ["a.md:5:1 - Unknown word (bad new)"]


def test_reports_a_word_on_an_edited_line(base: str) -> None:
    """It should report an unknown word on a line that the change edits."""
    Path("a.md").write_text("bad new\nbad old\nthree\n")
    commit()
    assert check(base, lint) == ["a.md:1:1 - Unknown word (bad new)"]


def test_leaves_out_a_word_that_was_there(base: str) -> None:
    """It should not report a word on a line that only moved down."""
    Path("a.md").write_text("zero\none\nbad old\nthree\n")
    commit()
    assert check(base, lint) == []


def test_leaves_out_the_line_after_a_removal(base: str) -> None:
    """It should not report a word next to a line that the change only removes."""
    Path("a.md").write_text("bad old\nthree\n")
    commit()
    assert check(base, lint) == []


def test_reports_each_line_of_a_new_file(base: str) -> None:
    """It should report the unknown words of a file that the change adds."""
    Path("b c.md").write_text("bad new\n")
    commit()
    assert check(base, lint) == ["b c.md:1:1 - Unknown word (bad new)"]


def test_leaves_out_the_old_lines_of_a_moved_file(base: str) -> None:
    """It should report only the edited lines of a file that the change moves."""
    lines = "".join(f"line {number}\n" for number in range(20))
    Path("a.md").write_text(f"bad old\n{lines}")
    moved = commit()
    git("mv", "a.md", "[id] b.md")
    Path("[id] b.md").write_text(f"bad old\n{lines}bad new\n")
    commit()
    assert check(moved, lint) == ["[id] b.md:22:1 - Unknown word (bad new)"]


def test_reads_an_added_line_that_looks_like_a_header(base: str) -> None:
    """It should not take the text of a line for the header of another file."""
    Path("a.md").write_text("++ b/other.md\none\nbad old\nthree\nbad new")
    commit()
    assert check(base, lint) == ["a.md:5:1 - Unknown word (bad new)"]


def test_does_not_lint_a_removed_file(base: str) -> None:
    """It should not run the linter when the change only removes files."""
    Path("a.md").unlink()
    commit()

    def fail(_: list[str]) -> subprocess.CompletedProcess[str]:
        raise AssertionError("linted")

    assert check(base, fail) == []


def test_fails_when_the_linter_cannot_run(base: str) -> None:
    """It should raise when the linter fails and reports no issue."""
    Path("a.md").write_text("two\n")
    commit()
    with pytest.raises(RuntimeError, match="status 1"):
        check(base, lambda _: subprocess.CompletedProcess([], 1, "bad config\n"))


class FakePnpm:
    """A fake `pnpm` that records its arguments and input, and answers as CSpell."""

    def __init__(self, path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        self.path = path
        body = """#!/usr/bin/env bash
cd "$(dirname "$0")"
printf '%s\\n' "$@" > arguments
cat > input
cat output
exit "$(cat status)"
"""
        write_stubs(path, {"pnpm": body})
        monkeypatch.setenv("PATH", stub_env(path)["PATH"])
        self.answer("", 0)

    def answer(self, output: str, status: int) -> None:
        """Sets what the next runs print and the status that they exit with."""
        (self.path / "output").write_text(output)
        (self.path / "status").write_text(str(status))

    @property
    def arguments(self) -> list[str]:
        return read_lines(self.path / "arguments")

    @property
    def input(self) -> list[str]:
        return read_lines(self.path / "input")


@pytest.fixture
def pnpm(
    tmp_path_factory: pytest.TempPathFactory, monkeypatch: pytest.MonkeyPatch
) -> FakePnpm:
    return FakePnpm(tmp_path_factory.mktemp("bin"), monkeypatch)


def test_cspell_lints_the_files_of_its_input(pnpm: FakePnpm) -> None:
    """It should give CSpell each path on its input, and return its answer."""
    pnpm.answer("a.md:1:1 - Unknown word (bad)\n", 1)
    result = cspell(["a.md", "[id] b.md"])
    assert "check-spelling" in pnpm.arguments
    assert pnpm.arguments[-2:] == ["--file-list", "stdin"]
    assert pnpm.input == ["a.md", "[id] b.md"]
    assert result.stdout == "a.md:1:1 - Unknown word (bad)\n"
    assert result.returncode == 1


@pytest.fixture
def changed(base: str, monkeypatch: pytest.MonkeyPatch) -> None:
    """Adds lines to a.md and a new b.md, and sets the arguments of main to check
    them."""
    Path("a.md").write_text("one\nbad old\nthree\nbad new\nbad newer\n")
    Path("b.md").write_text("bad newest\n")
    commit()
    monkeypatch.setattr(sys, "argv", ["check_spelling.py", base])


@pytest.mark.usefixtures("changed")
def test_main_fails_and_prints_each_issue(
    pnpm: FakePnpm, capsys: pytest.CaptureFixture[str]
) -> None:
    """It should exit with 1 and print each issue on an added line."""
    issues = [
        "a.md:4:1 - Unknown word (bad new)",
        "a.md:5:1 - Unknown word (bad newer)",
        "b.md:1:1 - Unknown word (bad newest)",
    ]
    pnpm.answer("\n".join(["a.md:2:1 - Unknown word (bad old)", *issues]), 1)
    assert main() == 1
    assert pnpm.input == ["a.md", "b.md"]
    *printed, error = capsys.readouterr().out.splitlines()
    assert printed == issues
    assert error.startswith("::error::")


@pytest.mark.usefixtures("changed")
@pytest.mark.parametrize(
    ("output", "status"),
    [("", 0), ("a.md:2:1 - Unknown word (bad old)\n", 1)],
    ids=["no issue", "an issue that was there"],
)
def test_main_passes(
    pnpm: FakePnpm, capsys: pytest.CaptureFixture[str], output: str, status: int
) -> None:
    """It should exit with 0 and print nothing when no added line has an issue."""
    pnpm.answer(output, status)
    assert main() == 0
    assert capsys.readouterr().out == ""


@pytest.mark.usefixtures("changed")
def test_main_fails_when_cspell_is_missing(pnpm: FakePnpm) -> None:
    """It should raise when the workspace has no CSpell to run."""
    pnpm.answer("", 254)
    with pytest.raises(RuntimeError, match="status 254"):
        main()


@pytest.mark.usefixtures("changed")
def test_main_fails_when_pnpm_is_missing(
    tmp_path_factory: pytest.TempPathFactory, monkeypatch: pytest.MonkeyPatch
) -> None:
    """It should raise when there is no pnpm to run CSpell with."""
    git_only = tmp_path_factory.mktemp("bin")
    git_path = shutil.which("git")
    assert git_path is not None
    (git_only / "git").symlink_to(git_path)
    monkeypatch.setenv("PATH", str(git_only))
    with pytest.raises(FileNotFoundError, match="pnpm"):
        main()
