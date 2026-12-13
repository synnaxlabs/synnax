#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import subprocess
from pathlib import Path
from typing import Any

import pytest
import yaml
from scripts_common import FakeGH

GITHUB = Path(__file__).resolve().parents[2]
SCRIPT = GITHUB / "scripts" / "last_attempt.sh"
DRAINED = {"name": "Leave the pool until the limit resets", "conclusion": "success"}
# The jobs that post a run's report to Slack, by workflow, in runs that Agent - Requeue
# runs again.
POSTS = {
    "agent.bugs.yaml": ("slack", "Post the PRs the run opened"),
    "agent.console-qa.yaml": ("slack", "Post the issue link"),
    "agent.lint.yaml": ("report", "Post the report to Slack"),
    "agent.nightly.yaml": ("report", "Post the PRs to Slack"),
    "nightly.yaml": ("triage-report", "Post the triage to Slack"),
}


HOLD = "Hold the report for a later attempt"


def agent_job(
    conclusion: str,
    *steps: dict[str, str],
    runner: str = "host-agent-1-r1",
    attempt: int = 1,
) -> dict[str, Any]:
    return {
        "id": 2,
        "name": "Agent (core-1) / Run (claude)",
        "status": "completed",
        "conclusion": conclusion,
        "run_attempt": attempt,
        "runner_name": runner,
        "steps": list(steps),
    }


class Harness:
    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = {
            **os.environ,
            "PATH": f"{self.gh.bin_dir}:{os.environ['PATH']}",
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
            "GITHUB_RUN_ID": "7",
        }

    def run(self, *jobs: dict[str, Any], attempt: int = 1) -> str:
        self.gh.serve("api --paginate", {"jobs": list(jobs)})
        out = subprocess.run(
            [str(SCRIPT)],
            env={**self.env, "GITHUB_RUN_ATTEMPT": str(attempt)},
            capture_output=True,
            text=True,
            check=True,
        )
        return out.stdout.strip()


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestLastAttempt:
    def test_should_be_the_last_attempt_when_every_job_passed(
        self, harness: Harness
    ) -> None:
        assert harness.run(agent_job("success")) == "true"

    def test_should_not_be_the_last_when_a_job_stopped_at_a_usage_limit(
        self, harness: Harness
    ) -> None:
        assert harness.run(agent_job("failure", DRAINED)) == "false"

    def test_should_be_the_last_when_a_job_failed_for_another_cause(
        self, harness: Harness
    ) -> None:
        failed = agent_job("failure", runner="ubuntu-latest-1")
        assert harness.run(failed) == "true"

    def test_should_be_the_last_at_the_attempt_where_requeue_stops(
        self, harness: Harness
    ) -> None:
        assert harness.run(agent_job("failure", DRAINED), attempt=3) == "true"

    def test_should_not_be_the_last_when_requeue_ran_the_stopped_job_again(
        self, harness: Harness
    ) -> None:
        job = agent_job("failure", DRAINED, attempt=2)
        assert harness.run(job, attempt=2) == "false"

    def test_should_be_the_last_when_requeue_ran_only_the_report_job_again(
        self, harness: Harness
    ) -> None:
        assert harness.run(agent_job("failure", DRAINED), attempt=2) == "true"


class TestWorkflows:
    @pytest.mark.parametrize("workflow", POSTS)
    def test_should_post_only_from_the_last_attempt(self, workflow: str) -> None:
        job, name = POSTS[workflow]
        text = (GITHUB / "workflows" / workflow).read_text()
        steps = yaml.safe_load(text)["jobs"][job]["steps"]
        [check] = [s for s in steps if s.get("id") == "last"]
        assert ".github/scripts/last_attempt.sh" in check["run"]
        [post] = [s for s in steps if s.get("name") == name]
        assert "steps.last.outputs.last == 'true'" in post["if"]
        [hold] = [s for s in steps if s.get("name") == HOLD]
        assert hold["if"] == "steps.last.outputs.last == 'false'"

    def test_should_run_the_job_that_held_the_report_when_requeue_runs_none(
        self,
    ) -> None:
        text = (GITHUB / "workflows" / "agent.requeue.yaml").read_text()
        steps = yaml.safe_load(text)["jobs"]["requeue"]["steps"]
        [release] = [s for s in steps if HOLD in s.get("run", "")]
        assert release["if"] == "always() && steps.requeue.outputs.rerun != 'true'"
        assert "/rerun" in release["run"]

    def test_should_start_nothing_from_the_relay_when_the_report_ran_alone(
        self,
    ) -> None:
        starts = [s for s in RELAY_STEPS if s["name"].startswith(("Start ", "Decide "))]
        assert len(starts) == 3
        for step in starts:
            assert "steps.alone.outputs.alone != 'true'" in step["if"]


RELAY_STEPS = yaml.safe_load((GITHUB / "workflows" / "relay.failure.yaml").read_text())[
    "jobs"
]["relay"]["steps"]


def report_job(attempt: int, hold: str) -> dict[str, Any]:
    return {
        "id": 9,
        "name": "slack",
        "status": "completed",
        "conclusion": "success",
        "run_attempt": attempt,
        "steps": [{"name": HOLD, "conclusion": hold}],
    }


class TestRelay:
    """Tests for the relay check of an attempt that ran only the report job."""

    def alone(
        self, tmp_path: Path, *jobs: dict[str, Any], attempt: int, fail: bool = False
    ) -> str:
        harness = Harness(tmp_path)
        harness.gh.serve("api --paginate", {"jobs": list(jobs)})
        if fail:
            harness.gh.fail("api --paginate", "HTTP 502")
        [check] = [s for s in RELAY_STEPS if s.get("id") == "alone"]
        output = tmp_path / "output"
        subprocess.run(
            ["bash", "-e", "-o", "pipefail", "-c", check["run"]],
            env={
                **harness.env,
                "GITHUB_RUN_ATTEMPT": str(attempt),
                "GITHUB_OUTPUT": str(output),
            },
            check=True,
        )
        return output.read_text().strip()

    def test_should_relay_when_one_stopped_job_waits_after_another_ran_again(
        self, tmp_path: Path
    ) -> None:
        a = {**agent_job("success", attempt=2), "id": 3}
        b = agent_job("failure", DRAINED, attempt=1)
        out = self.alone(tmp_path, a, b, report_job(2, "success"), attempt=2)
        assert out == "alone=false"

    def test_should_not_relay_when_only_the_report_job_ran_again(
        self, tmp_path: Path
    ) -> None:
        b = agent_job("failure", DRAINED, attempt=1)
        out = self.alone(tmp_path, b, report_job(2, "skipped"), attempt=2)
        assert out == "alone=true"

    def test_should_relay_when_the_report_job_fails_alone(self, tmp_path: Path) -> None:
        b = agent_job("failure", DRAINED, attempt=1)
        report = {**report_job(2, "skipped"), "conclusion": "failure"}
        out = self.alone(tmp_path, b, report, attempt=2)
        assert out == "alone=false"

    def test_should_relay_when_the_check_fails(self, tmp_path: Path) -> None:
        out = self.alone(tmp_path, report_job(2, "skipped"), attempt=2, fail=True)
        assert out == "alone=false"
