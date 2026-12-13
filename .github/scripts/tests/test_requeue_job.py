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
from scripts_common import FakeGH

SCRIPT = Path(__file__).resolve().parents[1] / "requeue_job.sh"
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
