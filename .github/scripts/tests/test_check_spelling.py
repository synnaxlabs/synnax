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

from check_spelling import check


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
