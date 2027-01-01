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
from pathlib import Path

import pytest
from conftest import CopyrightRepo
from scripts_common import stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "check_go_generate.sh"


@pytest.fixture
def repo(copyright_repo: CopyrightRepo) -> CopyrightRepo:
    """Returns a repository with a hand-written and a generated file from last year."""
    shutil.copy(SCRIPT, copyright_repo.path / "scripts")
    (copyright_repo.path / "src").mkdir()
    copyright_repo.write("src/a.go", copyright_repo.year - 1)
    copyright_repo.write("src/kind_string.go", copyright_repo.year - 1)
    copyright_repo.run(
        *("git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "i")
    )
    return copyright_repo


def check(repo: CopyrightRepo, generated: str) -> subprocess.CompletedProcess[str]:
    """Runs the check with a `go generate` that writes generated with no header."""
    bin_dir = write_stubs(
        repo.path / "bin",
        {"go": f"#!/bin/bash\nprintf '%s\\n' '{generated}' > kind_string.go\n"},
    )
    return subprocess.run(
        ["bash", "scripts/check_go_generate.sh", "src"],
        cwd=repo.path,
        env=stub_env(bin_dir),
        capture_output=True,
        text=True,
    )


class TestCheckGoGenerate:
    """Runs check_go_generate.sh with a stub `go`."""

    def test_should_accept_files_that_differ_only_in_the_header_year(
        self, repo: CopyrightRepo
    ) -> None:
        result = check(repo, "package x")
        assert result.returncode == 0, result.stdout

    def test_should_leave_the_committed_headers_after_it_passes(
        self, repo: CopyrightRepo
    ) -> None:
        assert check(repo, "package x").returncode == 0
        assert repo.year_of("src/a.go") == repo.year - 1
        assert repo.year_of("src/kind_string.go") == repo.year - 1

    def test_should_reject_generated_code_that_changed(
        self, repo: CopyrightRepo
    ) -> None:
        result = check(repo, "package y")
        assert result.returncode == 1
        assert "+package y" in result.stdout
