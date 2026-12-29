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
from typing import Any

import pytest
import yaml
from scripts_common import FakeGH, stub_env

SCRIPTS = Path(__file__).resolve().parents[1]
SCRIPT = SCRIPTS / "hold_issue_branch.sh"
WORKFLOWS = SCRIPTS.parent / "workflows"
BRANCH = "agent/issue-12-345-abcdef12"
ONLY_ISSUE_BRANCHES = "startsWith(github.event.pull_request.head.ref, 'agent/issue-')"


def verdict(
    login: str = "maintainer", state: str = "APPROVED", *, sha: str = "head"
) -> dict[str, Any]:
    """A review that a person left on a commit of the pull request."""
    return {"user": {"login": login, "type": "User"}, "state": state, "commit_id": sha}


class Harness:
    """A fake gh serving the reviews of pull request 42 and the maintainer's access."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.output = path / "output"
        self.output.touch()
        self.env = stub_env(
            self.gh.bin_dir,
            GITHUB_OUTPUT=str(self.output),
            GITHUB_REPOSITORY="synnaxlabs/synnax",
        )
        self.verdicts()
        self.permission("maintainer", "write")

    def verdicts(self, *reviews: dict[str, Any]) -> None:
        self.gh.serve("api */pulls/42/reviews*", list(reviews))

    def permission(self, login: str, permission: str) -> None:
        self.gh.serve(
            f"api */collaborators/{login}/permission", {"permission": permission}
        )

    def run(self, ref: str = BRANCH) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), "42", "head", ref],
            env=self.env,
            capture_output=True,
            text=True,
        )


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestHold:
    def test_should_hold_an_issue_agent_head_without_an_approval(
        self, harness: Harness
    ) -> None:
        result = harness.run()
        assert result.returncode == 1
        assert "::error::" in result.stdout
        assert harness.output.read_text() == "held=true\n"

    def test_should_pass_an_issue_agent_head_that_a_maintainer_approved(
        self, harness: Harness
    ) -> None:
        harness.verdicts(verdict())
        assert harness.run().returncode == 0
        assert harness.output.read_text() == ""

    def test_should_hold_a_new_push_after_an_approval(self, harness: Harness) -> None:
        harness.verdicts(verdict(sha="earlier"))
        assert harness.run().returncode == 1

    def test_should_hold_a_head_whose_approval_was_taken_back(
        self, harness: Harness
    ) -> None:
        harness.verdicts(verdict(), verdict(state="CHANGES_REQUESTED"))
        assert harness.run().returncode == 1

    def test_should_not_count_an_approval_without_write_access(
        self, harness: Harness
    ) -> None:
        harness.verdicts(verdict("reader"))
        harness.permission("reader", "read")
        assert harness.run().returncode == 1

    @pytest.mark.parametrize("ref", ["sy-1234-fix", "agent/claude/fix", "issue-12"])
    def test_should_not_hold_another_branch(self, harness: Harness, ref: str) -> None:
        assert harness.run(ref).returncode == 0
        assert harness.gh.calls() == []
        assert harness.output.read_text() == ""

    def test_should_fail_when_the_reviews_cannot_be_read(
        self, harness: Harness
    ) -> None:
        harness.gh.fail("api */pulls/42/reviews*", "HTTP 404")
        assert harness.run().returncode != 0


def needs(job: dict[str, Any]) -> list[str]:
    value = job.get("needs", [])
    return [value] if isinstance(value, str) else value


def jobs(workflow: str) -> dict[str, Any]:
    graph: dict[str, Any] = yaml.safe_load((WORKFLOWS / workflow).read_text())["jobs"]
    return graph


def held(workflow: str, gate: str) -> set[str]:
    """Returns the jobs of the workflow that wait for the gate job."""
    graph = jobs(workflow)

    def waits(name: str) -> bool:
        return name == gate or any(waits(n) for n in needs(graph[name]))

    return {name for name in graph if waits(name)}


class TestWorkflow:
    @pytest.mark.parametrize(
        ("workflow", "gate"),
        [
            ("ci.yaml", "changes"),
            ("preview.yaml", "build"),
            ("check.classify.yaml", "pick"),
            ("codeql.yaml", "changes"),
            ("preview.site.yaml", "deploy"),
        ],
    )
    def test_should_hold_right_after_the_checkout(
        self, workflow: str, gate: str
    ) -> None:
        job = jobs(workflow)[gate]
        steps = job["steps"]
        [hold] = [
            i
            for i, step in enumerate(steps)
            if "hold_issue_branch.sh" in step.get("run", "")
        ]
        # A branch that is not an issue agent's never runs the script, which main may
        # not have yet.
        assert steps[hold].get("if") == ONLY_ISSUE_BRANCHES
        # The merge ref check of CodeQL holds its whole script in the workflow.
        assert all(
            s.get("uses", "").startswith("actions/checkout@")
            or s.get("name") == "Fail without the merge ref"
            for s in steps[:hold]
        )
        # The checkout of the scripts gets more tries, which run only after the first.
        [scripts] = [s for s in steps[:hold] if s.get("id") == "scripts-checkout"]
        assert scripts["with"]["ref"] == "${{ github.event.repository.default_branch }}"
        assert scripts["with"]["sparse-checkout"] == ".github/scripts"
        assert scripts["with"]["repository"] == "${{ github.repository }}"
        path = scripts["with"]["path"]
        assert scripts.get("if") == ONLY_ISSUE_BRANCHES
        run = steps[hold]["run"].split()
        assert run[0] == f"{path}/.github/scripts/hold_issue_branch.sh"
        assert steps[hold]["id"] == "hold"
        env = steps[hold]["env"]
        assert env["HEAD_REF"] == "${{ github.event.pull_request.head.ref }}"
        assert env["HEAD_SHA"] == "${{ github.event.pull_request.head.sha }}"
        assert job["permissions"]["pull-requests"] in ("read", "write")

    def test_should_hold_every_ci_job_that_can_run_code(self) -> None:
        # Dependency review runs no code of the branch, and Fail fast runs only in a
        # merge group.
        outside = set(jobs("ci.yaml")) - held("ci.yaml", "changes")
        assert outside == {"dependency-review", "fail-fast"}

    def test_should_hold_the_deploy_of_a_preview(self) -> None:
        # Mark and Teardown run only scripts in .github/scripts/, which the agent
        # cannot change.
        outside = set(jobs("preview.yaml")) - held("preview.yaml", "build")
        assert outside == {"mark", "teardown"}

    def test_should_hold_every_compare_of_the_classifier(self) -> None:
        assert held("check.classify.yaml", "pick") == set(jobs("check.classify.yaml"))

    def test_should_hold_every_codeql_job(self) -> None:
        assert held("codeql.yaml", "changes") == set(jobs("codeql.yaml"))
        analyze = jobs("codeql.yaml")["analyze"]
        assert "needs.changes.result != 'failure'" in analyze["if"]

    def test_should_hold_every_job_of_a_site_preview(self) -> None:
        assert set(jobs("preview.site.yaml")) == {"deploy"}
        for job in jobs("preview.sites.yaml").values():
            assert job["uses"] == "./.github/workflows/preview.site.yaml"

    @pytest.mark.parametrize("workflow", ["ci.yaml", "codeql.yaml"])
    def test_should_not_wake_the_shepherd_for_a_held_head(self, workflow: str) -> None:
        graph = jobs(workflow)
        assert graph["changes"]["outputs"]["held"] == "${{ steps.hold.outputs.held }}"
        shepherd = graph["shepherd"]
        assert "changes" in needs(shepherd)
        assert "needs.changes.outputs.held != 'true'" in shepherd["if"]
