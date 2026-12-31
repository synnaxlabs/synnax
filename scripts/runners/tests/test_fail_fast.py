#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest
import synnax as sy

from conftest import Client, Clock, Server, disabled_log, github
from fail_fast import RETRY_INTERVAL, FailFast
from github import API, REPO

RUN = 7
SHA = "39bcfc9"
BRANCH = "gh-readonly-queue/main/pr-42-39bcfc9"
NOW = sy.TimeStamp(1_800_000_000 * sy.TimeSpan.SECOND)
CANCEL = f"{API}/repos/{REPO}/actions/runs/{RUN}/cancel"
RERUN = ("merge.rerun.yaml", {"ref": "main", "inputs": {"run": str(RUN)}})


def job(
    name: str = "Core / Test",
    conclusion: str = "failure",
    *,
    attempt: int = 1,
    branch: str = BRANCH,
    workflow: str = "CI",
) -> dict:
    return {
        "run_id": RUN,
        "run_attempt": attempt,
        "name": name,
        "conclusion": conclusion,
        "head_branch": branch,
        "head_sha": SHA,
        "workflow_name": workflow,
    }


def run(*, status: str = "in_progress", attempt: int = 1) -> dict:
    return {"status": status, "run_attempt": attempt}


@pytest.fixture
def server() -> Server:
    s = Server(Clock())
    s.heads[BRANCH] = SHA
    s.runs[RUN] = run()
    return s


@pytest.fixture
def fail_fast(client: Client, server: Server) -> FailFast:
    return FailFast(github=github(server), log=disabled_log(client))


class TestFailFast:
    """Tests for cancelling a merge group run on its first failed job."""

    @pytest.mark.parametrize("conclusion", ["failure", "timed_out", "cancelled"])
    def test_should_cancel_the_run_and_start_the_rerun(
        self, fail_fast: FailFast, server: Server, conclusion: str
    ) -> None:
        fail_fast.step([job(conclusion=conclusion)], now=NOW)
        assert server.cancels == [RUN]
        assert server.dispatches == [RERUN]

    @pytest.mark.parametrize("conclusion", ["success", "skipped"])
    def test_should_ignore_a_job_that_did_not_fail(
        self, fail_fast: FailFast, server: Server, conclusion: str
    ) -> None:
        fail_fast.step([job(conclusion=conclusion)], now=NOW)
        assert server.requests == []

    @pytest.mark.parametrize(
        "other", [job(branch="sy-1-fix"), job(workflow="CodeQL")], ids=["pr", "codeql"]
    )
    def test_should_ignore_a_run_that_is_not_ci_of_a_merge_group(
        self, fail_fast: FailFast, server: Server, other: dict
    ) -> None:
        fail_fast.step([other], now=NOW)
        assert server.requests == []

    def test_should_cancel_a_run_only_once(
        self, fail_fast: FailFast, server: Server
    ) -> None:
        fail_fast.step([job(), job("Pluto / Test", "cancelled")], now=NOW)
        fail_fast.step([job("Cesium / Test", "cancelled")], now=NOW)
        assert server.cancels == [RUN]
        assert server.dispatches == [RERUN]

    def test_should_not_rerun_a_second_attempt(
        self, fail_fast: FailFast, server: Server
    ) -> None:
        fail_fast.step([job()], now=NOW)
        server.runs[RUN] = run(attempt=2)
        fail_fast.step([job(attempt=2)], now=NOW)
        assert server.cancels == [RUN, RUN]
        assert server.dispatches == [RERUN]

    def test_should_leave_a_newer_attempt_running(
        self, fail_fast: FailFast, server: Server
    ) -> None:
        server.runs[RUN] = run(attempt=2)
        fail_fast.step([job()], now=NOW)
        assert server.cancels == []
        assert server.dispatches == []

    @pytest.mark.parametrize("heads", [{}, {BRANCH: "0000000"}], ids=["gone", "moved"])
    def test_should_ignore_a_group_the_queue_destroyed(
        self, fail_fast: FailFast, server: Server, heads: dict[str, str]
    ) -> None:
        server.heads = heads
        fail_fast.step([job(conclusion="cancelled")], now=NOW)
        assert server.cancels == []
        assert server.dispatches == []

    def test_should_start_the_rerun_of_a_run_that_already_completed(
        self, fail_fast: FailFast, server: Server
    ) -> None:
        server.runs[RUN] = run(status="completed")
        fail_fast.step([job()], now=NOW)
        assert server.cancels == []
        assert server.dispatches == [RERUN]

    def test_should_ignore_a_job_that_failed_after_ok_passed(
        self, fail_fast: FailFast, server: Server
    ) -> None:
        fail_fast.step([job("OK", "success"), job("Coverage")], now=NOW)
        assert server.requests == []

    def test_should_start_the_rerun_when_only_the_failure_of_ok_arrived(
        self, fail_fast: FailFast, server: Server
    ) -> None:
        fail_fast.step([job("OK"), job()], now=NOW)
        assert server.cancels == [RUN]
        assert server.dispatches == [RERUN]

    def test_should_retry_a_cancel_that_github_failed(
        self, fail_fast: FailFast, server: Server
    ) -> None:
        server.failures[CANCEL] = 502
        fail_fast.step([job()], now=NOW)
        assert server.dispatches == []
        fail_fast.step([], now=NOW + RETRY_INTERVAL - sy.TimeSpan.SECOND)
        assert server.cancels == []
        fail_fast.step([], now=NOW + RETRY_INTERVAL)
        assert server.cancels == [RUN]
        assert server.dispatches == [RERUN]

    def test_should_not_retry_a_cancel_that_github_refused(
        self, fail_fast: FailFast, server: Server
    ) -> None:
        server.failures[CANCEL] = 403
        fail_fast.step([job()], now=NOW)
        fail_fast.step([], now=NOW + RETRY_INTERVAL)
        assert server.cancels == []
        assert server.dispatches == []
