#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import os
import subprocess
from pathlib import Path

import pytest
from scripts_common import FakeGH

SCRIPT = Path(__file__).resolve().parents[1] / "sync_runner_group.sh"
WORKFLOWS = "synnaxlabs/synnax/.github/workflows"
MAIN = [
    f"{WORKFLOWS}/agent.yaml@refs/heads/main",
    f"{WORKFLOWS}/release.yaml@refs/heads/main",
]


def entries(branch: str) -> list[str]:
    ref = f"refs/heads/{branch}"
    return [
        f"{WORKFLOWS}/{name}@{ref}"
        for name in ("agent.yaml", "audit.migration.yaml", "release.yaml")
    ]


class Harness:
    """A fake gh serving a runner group and the release branches."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = {
            **os.environ,
            "PATH": f"{self.gh.bin_dir}:{os.environ['PATH']}",
            "GH_API_RETRY_DELAY": "0",
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
        }

    def group(
        self, workflows: list[str], *, restricted: bool = True, repositories: int = 1
    ) -> None:
        self.gh.serve(
            "api orgs/synnaxlabs/actions/runner-groups/5",
            {
                "id": 5,
                "name": "agent-runners",
                "visibility": "selected",
                "allows_public_repositories": True,
                "restricted_to_workflows": restricted,
                "selected_workflows": workflows,
            },
        )
        self.gh.serve(
            "api orgs/synnaxlabs/actions/runner-groups/5/repositories",
            {"total_count": repositories},
        )

    def branches(self, *names: str) -> None:
        """Serves release branches that hold every workflow the group runs."""
        for name in names:
            self.workflows(name, "agent.yaml", "audit.migration.yaml", "release.yaml")
        refs = [{"ref": f"refs/heads/{name}"} for name in names]
        self.gh.serve("api repos/*/git/matching-refs/heads/release/", refs)

    def workflows(self, branch: str, *names: str) -> None:
        """Sets the workflow files on a branch."""
        listing = [{"name": name} for name in (*names, "ci.yaml")]
        pattern = f"api */contents/.github/workflows[?]ref=refs/heads/{branch}"
        self.gh.serve(pattern, listing)

    def run(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), "5"], env=self.env, capture_output=True, text=True
        )

    def patched(self) -> list[str] | None:
        """Returns the workflows the script set on the group, or None if it set none."""
        bodies = [body for body in self.gh.inputs() if body is not None]
        if not bodies:
            return None
        assert len(bodies) == 1
        body = json.loads(bodies[0])
        assert body["restricted_to_workflows"] is True
        # GitHub's schema requires the name and defaults the settings left out.
        assert body["name"] == "agent-runners"
        # A visibility in the update clears the group's repositories.
        assert "visibility" not in body
        assert body["allows_public_repositories"] is True
        workflows: list[str] = body["selected_workflows"]
        return workflows


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestSyncRunnerGroup:
    """Tests for syncing a runner group with the release branches."""

    def test_adds_the_entries_of_a_new_release_branch(self, harness: Harness) -> None:
        harness.group(MAIN)
        harness.branches("release/0.62")
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.patched() == sorted(MAIN + entries("release/0.62"))
        assert f"added {WORKFLOWS}/agent.yaml@refs/heads/release/0.62" in result.stdout

    def test_fails_when_the_group_has_no_repositories(self, harness: Harness) -> None:
        harness.group(MAIN + entries("release/0.62"), repositories=0)
        harness.branches("release/0.62")
        result = harness.run()
        assert result.returncode != 0
        assert "runner group 5 has no repositories" in result.stderr
        assert harness.patched() is None

    def test_removes_the_entries_of_a_deleted_release_branch(
        self, harness: Harness
    ) -> None:
        harness.group(MAIN + entries("release/0.61") + entries("release/0.62"))
        harness.branches("release/0.62")
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.patched() == sorted(MAIN + entries("release/0.62"))
        assert (
            f"removed {WORKFLOWS}/release.yaml@refs/heads/release/0.61" in result.stdout
        )

    def test_adds_only_the_workflows_a_branch_has(self, harness: Harness) -> None:
        harness.group(MAIN)
        harness.branches("release/0.58")
        harness.workflows("release/0.58", "release.yaml")
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.patched() == sorted(
            [*MAIN, f"{WORKFLOWS}/release.yaml@refs/heads/release/0.58"]
        )

    def test_keeps_other_workflows_listed_at_a_release_branch(
        self, harness: Harness
    ) -> None:
        manual = f"{WORKFLOWS}/agent.task.yaml@refs/heads/release/0.61"
        harness.group([*MAIN, manual, *entries("release/0.61")])
        harness.branches("release/0.62")
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.patched() == sorted([*MAIN, manual, *entries("release/0.62")])

    def test_changes_nothing_when_the_group_is_in_sync(self, harness: Harness) -> None:
        harness.group(MAIN + entries("release/0.62"))
        harness.branches("release/0.62")
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.patched() is None
        assert "lists every release branch" in result.stdout

    def test_keeps_the_entries_of_other_repositories(self, harness: Harness) -> None:
        other = "synnaxlabs/other/.github/workflows/release.yaml@refs/heads/release/1.0"
        harness.group([*MAIN, other])
        harness.branches()
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.patched() is None

    def test_fails_when_the_group_allows_every_workflow(self, harness: Harness) -> None:
        harness.group([], restricted=False)
        harness.branches("release/0.62")
        result = harness.run()
        assert result.returncode != 0
        assert "allows every workflow" in result.stderr
        assert harness.patched() is None

    def test_fails_loud_when_the_group_cannot_be_read(self, harness: Harness) -> None:
        harness.gh.fail("api orgs/*", "HTTP 403")
        result = harness.run()
        assert result.returncode != 0
        assert harness.patched() is None

    def test_fails_loud_when_a_branch_cannot_be_read(self, harness: Harness) -> None:
        harness.group(MAIN)
        harness.branches("release/0.62")
        harness.gh.fail("api */contents/*", "HTTP 404")
        result = harness.run()
        assert result.returncode != 0
        assert harness.patched() is None

    def test_retries_a_read_that_github_failed(self, harness: Harness) -> None:
        harness.group(MAIN)
        harness.branches("release/0.62")
        harness.gh.fail("api */contents/*", "HTTP 502")
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.patched() == sorted(MAIN + entries("release/0.62"))
