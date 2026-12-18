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

ROOT = Path(__file__).resolve().parents[3]
SCRIPT = ROOT / ".github" / "scripts" / "requeue_job.sh"
DRAIN = {"name": "Leave the pool until the usage limit resets", "conclusion": "success"}
LOST = (
    "The job was not acquired by Runner of type self-hosted even after multiple "
    "attempts"
)


def job(
    id: int,
    name: str,
    conclusion: str,
    runner: str | None,
    steps: list[dict[str, Any]] | None = None,
) -> dict[str, Any]:
    return {
        "id": id,
        "name": name,
        "conclusion": conclusion,
        "runner_name": runner,
        "steps": steps or [],
    }


def stopped(id: int) -> dict[str, Any]:
    """An agent job that stopped at the usage limit of its login."""
    name = f"Agent ({id}) / Run (claude)"
    return job(id, name, "failure", "host-agent-1-r1", [DRAIN])


def notes(*messages: str) -> list[dict[str, str]]:
    return [{"message": m} for m in messages]


class Harness:
    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = {
            **os.environ,
            "PATH": f"{self.gh.bin_dir}:{os.environ['PATH']}",
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
        }

    def jobs(self, *jobs: dict[str, Any]) -> None:
        self.gh.serve("api --paginate", {"jobs": list(jobs)})

    def annotate(self, id: int, *messages: str) -> None:
        self.gh.serve(f"api */check-runs/{id}/annotations", notes(*messages))

    def run(self, conclusion: str = "failure") -> str:
        out = subprocess.run(
            [str(SCRIPT), "7", conclusion],
            env=self.env,
            capture_output=True,
            text=True,
            check=True,
        )
        return out.stdout


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestRequeueJob:
    def test_should_pick_a_job_cancelled_before_its_runner_took_it(
        self, harness: Harness
    ) -> None:
        harness.jobs(
            job(1, "Prepare the review", "success", "control-1"),
            job(2, "Review", "cancelled", ""),
        )
        harness.annotate(2, LOST)
        assert harness.run() == "2\tfalse\tReview\n"

    def test_should_pick_a_job_cancelled_with_no_runner_name_field(
        self, harness: Harness
    ) -> None:
        harness.jobs(job(2, "Shepherd (7) / Agent / Run (claude)", "cancelled", None))
        harness.annotate(2, LOST)
        assert harness.run() == "2\tfalse\tShepherd (7) / Agent / Run (claude)\n"

    @pytest.mark.parametrize(
        "message",
        [
            "The run was canceled by @pjdotson.",
            "Canceling since a higher priority waiting request for "
            "review-sedosaur-7-live exists",
        ],
    )
    def test_should_skip_a_job_that_a_person_or_concurrency_cancelled(
        self, harness: Harness, message: str
    ) -> None:
        harness.jobs(job(2, "Review", "cancelled", ""))
        harness.annotate(2, message)
        assert harness.run() == ""

    def test_should_skip_a_lost_job_of_a_cancelled_run(self, harness: Harness) -> None:
        harness.jobs(job(2, "Review", "cancelled", ""))
        harness.annotate(2, LOST)
        assert harness.run("cancelled") == ""

    def test_should_skip_a_cancelled_job_that_a_runner_took(
        self, harness: Harness
    ) -> None:
        harness.jobs(job(2, "Review", "cancelled", "host-review-1-r1"))
        harness.annotate(2, "The runner has received a shutdown signal.")
        assert harness.run() == ""

    def test_should_skip_a_lost_job_that_is_not_an_agent_job(
        self, harness: Harness
    ) -> None:
        harness.jobs(job(2, "Prepare the review", "cancelled", ""))
        harness.annotate(2, LOST)
        assert harness.run() == ""

    def test_should_pick_a_job_whose_seat_shut_down(self, harness: Harness) -> None:
        harness.jobs(job(3, "Review", "failure", "host-review-1-r2"))
        harness.annotate(3, "The runner has received a shutdown signal.")
        assert harness.run() == "3\tfalse\tReview\n"

    def test_should_pick_a_job_whose_runner_service_restarted(
        self, harness: Harness
    ) -> None:
        harness.jobs(job(3, "Review", "failure", "host-review-1-r2"))
        harness.annotate(3, "The operation was canceled.")
        log = "2026-12-10T23:50:53Z ##[error]The runner has received a shutdown signal"
        harness.gh.serve("api --allow-escape-sequences", log)
        assert harness.run() == "3\tfalse\tReview\n"

    def test_should_skip_a_failure_on_a_runner_that_is_not_a_seat(
        self, harness: Harness
    ) -> None:
        harness.jobs(job(3, "Review", "failure", "control-1"))
        assert harness.run() == ""

    def test_should_pick_a_drained_job_of_a_cancelled_run(
        self, harness: Harness
    ) -> None:
        drain = {
            "name": "Leave the pool until the limit resets",
            "conclusion": "success",
        }
        harness.jobs(job(4, "Agent / Run (codex)", "failure", "x", [drain]))
        assert harness.run("cancelled") == "4\tlimit\tAgent / Run (codex)\n"

    def test_should_pick_a_job_that_found_no_login_on_its_seat(
        self, harness: Harness
    ) -> None:
        read = {"name": "Read the Claude login", "conclusion": "failure"}
        harness.jobs(job(5, "Review", "failure", "host-review-1-r1", [read]))
        assert harness.run() == "5\tfalse\tReview\n"

    def test_should_skip_a_job_that_found_no_login_on_a_runner_that_is_not_a_seat(
        self, harness: Harness
    ) -> None:
        read = {"name": "Read the Claude login", "conclusion": "failure"}
        harness.jobs(job(5, "Review", "failure", "control-1", [read]))
        assert harness.run() == ""

    def test_should_print_every_stopped_job_when_no_other_job_failed(
        self, harness: Harness
    ) -> None:
        harness.jobs(
            job(1, "Plan the slices", "success", "x"),
            stopped(2),
            job(3, "Agent (3) / Run (claude)", "failure", "host-agent-1-r2"),
            job(4, "Post to Slack", "skipped", ""),
        )
        harness.annotate(3, "The runner has received a shutdown signal.")
        assert harness.run() == (
            "2\tlimit\tAgent (2) / Run (claude)\n3\tfalse\tAgent (3) / Run (claude)\n"
        )

    @pytest.mark.parametrize(
        "other",
        [
            job(1, "Agent (1) / Run (claude)", "failure", "host-agent-1-r1"),
            job(1, "Agent (1) / Run (claude)", "cancelled", "host-agent-1-r1"),
            job(1, "Agent (1) / Run (claude)", "timed_out", "host-agent-1-r1"),
            job(1, "Plan the slices", "failure", "x"),
        ],
    )
    @pytest.mark.parametrize("last", [False, True])
    def test_should_print_only_the_first_stopped_job_when_another_job_failed(
        self, harness: Harness, other: dict[str, Any], last: bool
    ) -> None:
        jobs = [stopped(2), stopped(3)]
        jobs.insert(2 if last else 0, other)
        harness.jobs(*jobs)
        harness.annotate(1, "Process completed with exit code 1.")
        harness.gh.serve("api --allow-escape-sequences", "a real failure")
        assert harness.run() == "2\tlimit\tAgent (2) / Run (claude)\n"

    def test_should_not_count_the_relay_job_that_cancelled_its_own_run(
        self, harness: Harness
    ) -> None:
        relay = job(9, "Relay the failure / Relay", "cancelled", "control-1")
        harness.jobs(stopped(2), stopped(3), relay)
        assert len(harness.run("cancelled").splitlines()) == 2

    def test_should_print_a_lost_job_of_a_cancelled_run_after_a_stopped_job(
        self, harness: Harness
    ) -> None:
        lost = job(1, "Agent (1) / Run (claude)", "cancelled", "")
        harness.jobs(lost, stopped(2), stopped(3))
        harness.annotate(1, LOST)
        ids = [line.split("\t")[0] for line in harness.run("cancelled").splitlines()]
        assert ids == ["2", "3", "1"]


class TestRequeueStep:
    """Tests for the step of Agent - Requeue that runs the jobs again."""

    def requeue(
        self, harness: Harness, tmp_path: Path, *jobs: dict[str, Any], attempt: int = 1
    ) -> tuple[int, list[str], str]:
        harness.jobs(*jobs)
        harness.gh.serve("api -X")
        aws = harness.gh.bin_dir / "aws"
        aws.write_text(
            "#!/usr/bin/env bash\n"
            "case $2 in\n"
            "  list-secrets) echo login ;;\n"
            "  describe-secret) printf 'None\\tNone\\tNone\\t9999999999\\n' ;;\n"
            "esac\n"
        )
        aws.chmod(0o755)
        workflow = ROOT / ".github" / "workflows" / "agent.requeue.yaml"
        steps = yaml.safe_load(workflow.read_text())["jobs"]["requeue"]["steps"]
        [step] = [s for s in steps if s.get("id") == "requeue"]
        output = tmp_path / "output"
        output.touch()
        code = subprocess.run(
            ["bash", "-e", "-c", step["run"]],
            cwd=ROOT,
            env={
                **harness.env,
                "RUN": "7",
                "CONCLUSION": "cancelled",
                "ATTEMPT": str(attempt),
                "TITLE": "Agent - Bug hunt",
                "GITHUB_OUTPUT": str(output),
            },
        ).returncode
        prefix = "repos/synnaxlabs/synnax/actions/"
        posts = [c[3].removeprefix(prefix) for c in harness.gh.calls() if c[1] == "-X"]
        return code, posts, output.read_text()

    def test_should_run_six_stopped_jobs_again_in_one_attempt(
        self, harness: Harness, tmp_path: Path
    ) -> None:
        jobs = [stopped(id) for id in range(1, 7)]
        code, posts, output = self.requeue(harness, tmp_path, *jobs)
        assert (code, posts) == (0, ["runs/7/rerun-failed-jobs"])
        assert "rerun=true" in output

    def test_should_run_a_lost_job_again_with_the_stopped_job_of_its_run(
        self, harness: Harness, tmp_path: Path
    ) -> None:
        lost = job(1, "Agent (1) / Run (claude)", "cancelled", "")
        harness.annotate(1, LOST)
        _, posts, output = self.requeue(harness, tmp_path, lost, stopped(2))
        assert posts == ["runs/7/rerun-failed-jobs"]
        assert "drained=limit" in output

    def test_should_run_one_stopped_job_again_beside_a_real_failure(
        self, harness: Harness, tmp_path: Path
    ) -> None:
        failed = job(1, "Agent (1) / Run (claude)", "failure", "host-agent-1-r1")
        code, posts, _ = self.requeue(harness, tmp_path, failed, stopped(2), stopped(3))
        assert (code, posts) == (0, ["jobs/2/rerun"])

    def test_should_run_a_lone_stopped_job_again_alone(
        self, harness: Harness, tmp_path: Path
    ) -> None:
        assert self.requeue(harness, tmp_path, stopped(2))[1] == ["jobs/2/rerun"]

    def test_should_run_nothing_again_after_three_attempts(
        self, harness: Harness, tmp_path: Path
    ) -> None:
        jobs = stopped(2), stopped(3)
        code, posts, output = self.requeue(harness, tmp_path, *jobs, attempt=3)
        assert (code, posts) == (1, [])
        assert "reason=The run was tried 3 times" in output
