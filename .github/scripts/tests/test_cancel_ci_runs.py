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

import pytest
from scripts_common import FakeGH

SCRIPT = Path(__file__).resolve().parents[1] / "cancel_ci_runs.sh"
RUNS = "api */actions/workflows/ci.yaml/runs*"
# The fake matches the first two arguments, and only a cancel posts.
CANCEL = "api -X"
NOT_IN_PROGRESS = "gh: Cannot cancel a workflow run that is not in progress. (HTTP 409)"
COMPLETED = "gh: Cannot cancel a workflow run that is completed. (HTTP 409)"
NOT_QUEUED = "gh: Cannot cancel a workflow run that has not been queued yet. (HTTP 409)"
RERUN_NOT_QUEUED = (
    "gh: Cannot cancel a workflow re-run that has not yet queued. (HTTP 409)"
)
OTHER = "gh: Resource not accessible by integration (HTTP 403)"


@pytest.fixture
def gh(tmp_path: Path) -> FakeGH:
    gh = FakeGH(tmp_path)
    gh.serve(
        RUNS,
        {
            "workflow_runs": [
                {"id": 7, "status": "in_progress"},
                {"id": 8, "status": "completed"},
            ]
        },
    )
    return gh


def run(gh: FakeGH, wait: int = 60) -> subprocess.CompletedProcess[str]:
    env = {
        **os.environ,
        "PATH": f"{gh.bin_dir}:{os.environ['PATH']}",
        "GH_REPO": "synnaxlabs/synnax",
        "HEAD_SHA": "abc",
        "GH_API_RETRY_DELAY": "0",
        "CANCEL_RETRY_DELAY": "0",
        "CANCEL_WAIT_SECONDS": str(wait),
    }
    return subprocess.run([str(SCRIPT)], env=env, capture_output=True, text=True)


def cancels(gh: FakeGH) -> list[list[str]]:
    return [call for call in gh.calls() if call[-1].endswith("/cancel")]


class TestCancelCIRuns:
    def test_cancels_each_run_that_is_not_complete(self, gh: FakeGH) -> None:
        """Should cancel only the runs that the listing shows as not complete."""
        gh.serve(CANCEL, {})
        result = run(gh)
        assert result.returncode == 0, result.stderr
        assert result.stdout == "Cancelled run 7.\n"
        assert cancels(gh) == [
            ["api", "-X", "POST", "repos/synnaxlabs/synnax/actions/runs/7/cancel"]
        ]

    @pytest.mark.parametrize("message", [NOT_IN_PROGRESS, COMPLETED])
    def test_passes_a_run_that_finished_first(self, gh: FakeGH, message: str) -> None:
        """Should pass when the run finished between the listing and the cancel."""
        gh.serve_each(CANCEL, FakeGH.failure(message))
        result = run(gh)
        assert result.returncode == 0, result.stderr
        assert result.stdout == "Run 7 finished before the cancel.\n"
        assert len(cancels(gh)) == 1

    @pytest.mark.parametrize("message", [NOT_QUEUED, RERUN_NOT_QUEUED])
    def test_retries_a_run_that_is_not_queued(self, gh: FakeGH, message: str) -> None:
        """Should cancel a run again until GitHub has queued it."""
        gh.serve_each(CANCEL, FakeGH.failure(message), {})
        result = run(gh)
        assert result.returncode == 0, result.stderr
        assert result.stdout.endswith("Cancelled run 7.\n")
        assert len(cancels(gh)) == 2

    def test_fails_when_a_run_never_queues(self, gh: FakeGH) -> None:
        """Should fail when the run is not queued before the time runs out."""
        gh.serve_each(CANCEL, FakeGH.failure(NOT_QUEUED))
        result = run(gh, wait=0)
        assert result.returncode == 1
        assert "Runs 7 did not queue in time" in result.stderr
        assert len(cancels(gh)) == 1

    def test_cancels_the_other_runs_after_a_failure(self, gh: FakeGH) -> None:
        """Should cancel each other run when one cancel fails, then fail."""
        gh.serve(
            RUNS,
            {
                "workflow_runs": [
                    {"id": 7, "status": "in_progress"},
                    {"id": 8, "status": "pending"},
                    {"id": 9, "status": "requested"},
                ]
            },
        )
        gh.serve_each(CANCEL, FakeGH.failure(OTHER), FakeGH.failure(NOT_QUEUED), {})
        result = run(gh)
        assert result.returncode == 1
        assert OTHER in result.stderr
        assert "Cancelled run 9.\n" in result.stdout
        assert "Cancelled run 8.\n" in result.stdout
        assert [call[-1] for call in cancels(gh)] == [
            f"repos/synnaxlabs/synnax/actions/runs/{run}/cancel" for run in (7, 8, 9, 8)
        ]

    def test_passes_with_no_run_to_cancel(self, gh: FakeGH) -> None:
        """Should pass without a cancel when every run is complete."""
        gh.serve(RUNS, {"workflow_runs": [{"id": 8, "status": "completed"}]})
        result = run(gh)
        assert result.returncode == 0, result.stderr
        assert cancels(gh) == []

    @pytest.mark.parametrize(
        "message",
        [
            OTHER,
            "gh: Cannot cancel a workflow run that is locked. (HTTP 409)",
        ],
    )
    def test_fails_on_any_other_error(self, gh: FakeGH, message: str) -> None:
        """Should fail at once with GitHub's error."""
        gh.serve_each(CANCEL, FakeGH.failure(message))
        result = run(gh)
        assert result.returncode == 1
        assert message in result.stderr
        assert len(cancels(gh)) == 1

    def test_fails_when_the_listing_fails(self, gh: FakeGH) -> None:
        """Should fail without a cancel when the runs cannot be listed."""
        gh.serve_each(RUNS, FakeGH.failure("gh: Not Found (HTTP 404)"))
        result = run(gh)
        assert result.returncode != 0
        assert cancels(gh) == []
