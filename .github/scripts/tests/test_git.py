#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

import pytest
from scripts_common import git as run, init_repo

import git


@pytest.fixture
def repo(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    """A repository with one commit and itself as origin, as the working directory."""
    init_repo(tmp_path)
    run(tmp_path, "remote", "add", "origin", str(tmp_path))
    (tmp_path / "a.go").write_text("package a\n")
    run(tmp_path, "add", ".")
    run(tmp_path, "commit", "-qm", "base")
    monkeypatch.chdir(tmp_path)
    return tmp_path


class TestChanged:
    """Tests listing the changed files of a real repository."""

    def test_should_list_the_files_between_two_commits(self, repo: Path) -> None:
        base = run(repo, "rev-parse", "HEAD")
        (repo / "integration").mkdir()
        (repo / "integration" / "a.py").write_text("x = 1\n")
        run(repo, "add", ".")
        run(repo, "commit", "-qm", "head")
        head = run(repo, "rev-parse", "HEAD")
        assert git.changed(base, head) == ["integration/a.py"]

    def test_should_list_both_names_of_a_rename(self, repo: Path) -> None:
        base = run(repo, "rev-parse", "HEAD")
        run(repo, "mv", "a.go", "a_test.go")
        run(repo, "commit", "-qm", "rename")
        assert sorted(git.changed(base, "HEAD")) == ["a.go", "a_test.go"]
