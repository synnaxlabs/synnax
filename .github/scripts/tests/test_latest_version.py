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

SCRIPT = Path(__file__).resolve().parents[1] / "latest_version.sh"


class Repo:
    """A scratch Git repository with product tags."""

    def __init__(self, path: Path) -> None:
        self.path = path
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.email", "ci@synnaxlabs.com")
        self.git("config", "user.name", "ci")
        self.git("commit", "-q", "--allow-empty", "-m", "root")

    def git(self, *args: str) -> None:
        subprocess.run(["git", *args], cwd=self.path, check=True, capture_output=True)

    def tag(self, *names: str) -> None:
        for name in names:
            self.git("tag", name)


@pytest.fixture
def repo(tmp_path: Path) -> Repo:
    repo = Repo(tmp_path)
    repo.tag("core/v0.58.2", "console/v0.58.2", "driver/v0.58.2")
    return repo


def latest(repo: Repo, *, product: str, minor: str, candidates: bool = False) -> str:
    return subprocess.run(
        [str(SCRIPT), product, minor, "true" if candidates else "false"],
        cwd=repo.path,
        check=True,
        capture_output=True,
        text=True,
    ).stdout.strip()


class TestLatestVersion:
    """Tests for the highest release on a train."""

    def test_should_pick_the_highest_stable_on_the_train(self, repo: Repo) -> None:
        repo.tag("console/v0.58.3", "console/v0.58.10", "console/v0.59.0")
        assert latest(repo, product="console", minor="0.58") == "0.58.10"

    def test_should_skip_candidates_by_default(self, repo: Repo) -> None:
        repo.tag("console/v0.59.0-rc.1")
        assert latest(repo, product="console", minor="0.59") == ""
        assert (
            latest(repo, product="console", minor="0.59", candidates=True)
            == "0.59.0-rc.1"
        )

    def test_should_rank_a_stable_above_its_candidates(self, repo: Repo) -> None:
        repo.tag("driver/v0.59.0-rc.1", "driver/v0.59.0-rc.2", "driver/v0.59.0")
        assert latest(repo, product="driver", minor="0.59", candidates=True) == "0.59.0"

    def test_should_rank_a_later_candidate_above_an_earlier_stable(
        self, repo: Repo
    ) -> None:
        repo.tag("driver/v0.59.0", "driver/v0.59.1-rc.1")
        assert (
            latest(repo, product="driver", minor="0.59", candidates=True)
            == "0.59.1-rc.1"
        )
        assert latest(repo, product="driver", minor="0.59") == "0.59.0"

    def test_should_print_nothing_for_an_empty_train(self, repo: Repo) -> None:
        assert latest(repo, product="core", minor="0.60") == ""
