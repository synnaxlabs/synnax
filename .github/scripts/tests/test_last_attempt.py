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


def began(attempt: int) -> str:
    """Returns when an attempt of the run started."""
    return f"2026-12-15T0{attempt}:00:00Z"


def serve_run(gh: FakeGH, jobs: tuple[dict[str, Any], ...], attempt: int) -> None:
    """Serves the jobs as GitHub does in an attempt. The run_attempt of a given job is
    the attempt it ran in. GitHub copies a job that does not run again into the attempt
    with a new run_attempt and created_at. The copy keeps its started_at, unless the job
    was skipped. A job that runs can start in the second of its creation.
    """
    served = []
    for job in jobs:
        ran = attempt if job["conclusion"] == "skipped" else job["run_attempt"]
        times = {"created_at": began(attempt), "started_at": began(ran)}
        served.append({**job, "run_attempt": attempt, **times})
    gh.serve("api --paginate", {"jobs": served})


# The job that calls the check is still running.
CALLER = {"id": 8, "name": "caller", "status": "in_progress", "conclusion": None}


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
        caller = {**CALLER, "run_attempt": attempt, "steps": []}
        serve_run(self.gh, (*jobs, caller), attempt)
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
        skipped = {**agent_job("skipped"), "id": 3, "name": "Prune"}
        stopped = agent_job("failure", DRAINED)
        assert harness.run(stopped, skipped, attempt=2) == "true"

    def test_should_not_be_the_last_when_one_job_waits_after_another_ran_again(
        self, harness: Harness
    ) -> None:
        passed = {**agent_job("success", attempt=2), "id": 3}
        stopped = agent_job("failure", DRAINED)
        assert harness.run(passed, stopped, attempt=2) == "false"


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

    @pytest.mark.parametrize("workflow", POSTS)
    def test_should_post_in_a_step_that_requeue_finds(self, workflow: str) -> None:
        assert POSTS[workflow][1].startswith("Post the ")

    def test_should_post_from_requeue_only_when_no_report_posts(self) -> None:
        assert not requeue_posts("posted", cancelled=True)
        assert requeue_posts("", cancelled=True)
        assert not requeue_posts("", cancelled=False)
        assert requeue_posts("failure", cancelled=False)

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


def requeue_posts(state: str, *, cancelled: bool) -> bool:
    """Returns whether Agent - Requeue posts after a step of it failed."""
    text = (GITHUB / "workflows" / "agent.requeue.yaml").read_text()
    steps = yaml.safe_load(text)["jobs"]["requeue"]["steps"]
    ids = [s.get("id") for s in steps]
    [post] = [s for s in steps[ids.index("report") :] if "Post to Slack" in s["name"]]
    condition = post["if"]
    for term, value in {
        "failure()": "True",
        "steps.report.outputs.state": repr(state),
        "inputs.cancelled": str(cancelled),
        "&&": "and",
        "||": "or",
    }.items():
        condition = condition.replace(term, value)
    return bool(eval(condition))


class TestRequeueReport:
    """Tests for the step of Agent - Requeue that finds the report of a run."""

    RERUN = "api -X"

    def state(
        self, tmp_path: Path, *jobs: dict[str, Any], fail: bool = False
    ) -> tuple[int, str, Harness]:
        harness = Harness(tmp_path)
        harness.gh.serve("api --paginate", {"jobs": list(jobs)})
        harness.gh.serve(self.RERUN)
        if fail:
            harness.gh.fail(self.RERUN, "HTTP 502")
        text = (GITHUB / "workflows" / "agent.requeue.yaml").read_text()
        steps = yaml.safe_load(text)["jobs"]["requeue"]["steps"]
        [step] = [s for s in steps if s.get("id") == "report"]
        output = tmp_path / "output"
        output.touch()
        code = subprocess.run(
            ["bash", "-e", "-c", step["run"]],
            env={**harness.env, "RUN": "7", "GITHUB_OUTPUT": str(output)},
            cwd=GITHUB.parent,
        ).returncode
        # The last value of an output counts.
        state = output.read_text().splitlines()[-1]
        return code, state, harness

    def reruns(self, harness: Harness) -> list[str]:
        return [c[3] for c in harness.gh.calls() if c[1] == "-X"]

    def test_should_run_a_held_report_again(self, tmp_path: Path) -> None:
        jobs = agent_job("failure", DRAINED), report_job(1, "success")
        code, state, harness = self.state(tmp_path, *jobs)
        assert (code, state) == (0, "state=posted")
        assert self.reruns(harness) == ["repos/synnaxlabs/synnax/actions/jobs/9/rerun"]

    def test_should_leave_the_post_to_requeue_when_the_rerun_fails(
        self, tmp_path: Path
    ) -> None:
        code, state, _ = self.state(tmp_path, report_job(1, "success"), fail=True)
        assert code != 0
        assert state == "state=failure"
        assert requeue_posts("failure", cancelled=False)

    def test_should_find_a_report_that_posted(self, tmp_path: Path) -> None:
        report = report_job(3, "skipped")
        report["steps"].append({"name": "Post the issue link", "conclusion": "success"})
        _, state, harness = self.state(tmp_path, agent_job("failure", DRAINED), report)
        assert state == "state=posted"
        assert self.reruns(harness) == []

    def test_should_find_a_report_that_failed_to_post(self, tmp_path: Path) -> None:
        report = {**report_job(3, "skipped"), "conclusion": "failure"}
        report["steps"].append({"name": "Post the issue link", "conclusion": "failure"})
        assert self.state(tmp_path, report)[1] == "state=failure"

    def test_should_find_no_report(self, tmp_path: Path) -> None:
        assert self.state(tmp_path, agent_job("failure", DRAINED))[1] == "state="


class TestRelay:
    """Tests for the relay check of an attempt that ran only the report job."""

    def alone(
        self, tmp_path: Path, *jobs: dict[str, Any], attempt: int, fail: bool = False
    ) -> str:
        harness = Harness(tmp_path)
        caller = {**CALLER, "run_attempt": attempt, "steps": []}
        serve_run(harness.gh, (*jobs, caller), attempt)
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
        c = {**agent_job("skipped"), "id": 3, "name": "Prune"}
        out = self.alone(tmp_path, b, c, report_job(2, "skipped"), attempt=2)
        assert out == "alone=true"

    def test_should_relay_when_the_report_job_fails_alone(self, tmp_path: Path) -> None:
        b = agent_job("failure", DRAINED, attempt=1)
        report = {**report_job(2, "skipped"), "conclusion": "failure"}
        out = self.alone(tmp_path, b, report, attempt=2)
        assert out == "alone=false"

    def test_should_relay_when_the_check_fails(self, tmp_path: Path) -> None:
        out = self.alone(tmp_path, report_job(2, "skipped"), attempt=2, fail=True)
        assert out == "alone=false"
