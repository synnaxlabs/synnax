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

import git


class TestChanged:
    """Tests listing the changed files of a real repository."""

    def test_should_list_the_files_between_two_commits(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        def run(*args: str) -> str:
            return subprocess.run(
                ["git", "-c", "user.name=t", "-c", "user.email=t@t", *args],
                cwd=tmp_path,
                capture_output=True,
                text=True,
                check=True,
            ).stdout.strip()

        run("init", "-q")
        run("remote", "add", "origin", str(tmp_path))
        (tmp_path / "a.go").write_text("package a\n")
        run("add", ".")
        run("commit", "-qm", "base")
        base = run("rev-parse", "HEAD")
        (tmp_path / "integration").mkdir()
        (tmp_path / "integration" / "a.py").write_text("x = 1\n")
        run("add", ".")
        run("commit", "-qm", "head")
        head = run("rev-parse", "HEAD")
        monkeypatch.chdir(tmp_path)
        assert git.changed(base, head) == ["integration/a.py"]
