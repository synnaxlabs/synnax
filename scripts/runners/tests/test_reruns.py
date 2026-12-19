#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

import pytest
import synnax as sy

from common import Channels
from conftest import Client, Clock, Server, github
from github import API, REPO
from log import Log
from reruns import CHECK_INTERVAL, Reruns, outside

RUNNER = "ubuntu-build-bot-i-00cd"
RUN = 7
NOW = sy.TimeStamp(1_800_000_000 * sy.TimeSpan.SECOND)
ENDED = NOW - sy.TimeSpan.SECOND
STARTED = NOW - sy.TimeSpan.HOUR
RERUN = f"{API}/repos/{REPO}/actions/runs/{RUN}/rerun-failed-jobs"


def run(
    *,
    status: str = "completed",
    conclusion: str = "failure",
    event: str = "pull_request",
    attempt: int = 1,
) -> dict:
    return {
        "status": status,
        "conclusion": conclusion,
        "event": event,
        "run_attempt": attempt,
    }


@pytest.fixture
def server() -> Server:
    return Server(Clock())


@pytest.fixture
def state(tmp_path: Path) -> Path:
    return tmp_path / "reruns.json"


def create(client: Client, server: Server, state: Path) -> Reruns:
    log = Log(
        client=client, channels=Channels(client=client, enabled=False), channel="log"
    )
    return Reruns(github=github(server), log=log, path=state)


@pytest.fixture
def reruns(client: Client, server: Server, state: Path) -> Reruns:
    return create(client, server, state)


def step(
    r: Reruns,
    *,
    state: str = "stopping",
    commanded: tuple[sy.TimeStamp, bool] | None = (STARTED, True),
    now: sy.TimeStamp = NOW,
    ended: sy.TimeStamp | None = ENDED,
    found_at: sy.TimeStamp | None = None,
) -> None:
    r.step(
        cut={RUNNER: (RUN, ended)},
        states={RUNNER: state},
        found_at=now if found_at is None else found_at,
        commanded={} if commanded is None else {RUNNER: commanded},
        now=now,
    )


def run_reads(server: Server) -> int:
    url = f"{API}/repos/{REPO}/actions/runs/{RUN}"
    return sum(req.full_url == url for req in server.requests)


class TestOutside:
    """Tests for telling a stop outside the scaler from one of its own."""

    @pytest.mark.parametrize("state", ["stopping", "stopped"])
    def test_should_count_a_stop_after_the_scaler_started_the_instance(
        self, state: str
    ) -> None:
        assert outside(state, (STARTED, True), ended=ENDED)

    def test_should_count_a_stop_the_scaler_never_commanded(self) -> None:
        assert outside("stopping", None, ended=ENDED)

    def test_should_count_a_stop_during_a_job_in_progress(self) -> None:
        assert outside("stopping", (STARTED, True), ended=None)

    @pytest.mark.parametrize("state", ["running", "pending", None])
    def test_should_skip_an_instance_that_is_not_going_down(
        self, state: str | None
    ) -> None:
        assert not outside(state, None, ended=ENDED)

    def test_should_skip_a_stop_of_the_scaler(self) -> None:
        assert not outside("stopping", (ENDED, False), ended=ENDED)

    def test_should_skip_a_start_of_the_scaler_after_the_job_ended(self) -> None:
        assert not outside("stopped", (NOW, True), ended=ENDED)


class TestReruns:
    """Tests for rerunning the failed jobs of a run that a stop cut short."""

    def test_should_rerun_the_failed_jobs_once_the_run_completes(
        self, reruns: Reruns, server: Server
    ) -> None:
        server.runs[RUN] = run(status="in_progress")
        step(reruns)
        assert server.reruns == []
        server.runs[RUN] = run()
        step(reruns, now=NOW + CHECK_INTERVAL)
        assert server.reruns == [RUN]

    def test_should_rerun_a_run_only_once(self, reruns: Reruns, server: Server) -> None:
        server.runs[RUN] = run()
        step(reruns)
        step(reruns, now=NOW + CHECK_INTERVAL)
        step(reruns, now=NOW + 2 * CHECK_INTERVAL)
        assert server.reruns == [RUN]

    def test_should_not_rerun_a_run_past_its_first_attempt(
        self, reruns: Reruns, server: Server
    ) -> None:
        server.runs[RUN] = run(attempt=2)
        step(reruns)
        assert server.reruns == []

    def test_should_leave_a_merge_group_run_to_merge_rerun(
        self, reruns: Reruns, server: Server
    ) -> None:
        server.runs[RUN] = run(event="merge_group")
        step(reruns)
        assert server.reruns == []

    @pytest.mark.parametrize("conclusion", ["success", "cancelled"])
    def test_should_not_rerun_a_run_that_did_not_fail(
        self, reruns: Reruns, server: Server, conclusion: str
    ) -> None:
        server.runs[RUN] = run(conclusion=conclusion)
        step(reruns)
        assert server.reruns == []

    def test_should_not_rerun_after_a_stop_of_the_scaler(
        self, reruns: Reruns, server: Server
    ) -> None:
        server.runs[RUN] = run()
        step(reruns, commanded=(ENDED, False))
        assert server.reruns == []
        assert run_reads(server) == 0

    def test_should_rerun_a_job_that_ended_as_the_instance_went_down(
        self, reruns: Reruns, server: Server
    ) -> None:
        server.runs[RUN] = run()
        step(reruns, state="running", now=NOW - 5 * sy.TimeSpan.SECOND)
        step(reruns)
        assert server.reruns == [RUN]

    def test_should_judge_a_cut_by_the_time_of_the_ec2_read(
        self, reruns: Reruns, server: Server
    ) -> None:
        server.runs[RUN] = run()
        read = NOW - 5 * sy.TimeSpan.SECOND
        # A slow cycle ends long after the read that found the instance running.
        step(reruns, state="running", found_at=read, now=NOW + sy.TimeSpan.MINUTE)
        step(reruns, now=NOW + 2 * sy.TimeSpan.MINUTE)
        assert server.reruns == [RUN]

    def test_should_not_rerun_a_job_that_failed_before_the_stop(
        self, reruns: Reruns, server: Server
    ) -> None:
        server.runs[RUN] = run()
        before = NOW - sy.TimeSpan.MINUTE
        step(reruns, state="running", now=NOW - 5 * sy.TimeSpan.SECOND, ended=before)
        step(reruns, ended=before)
        assert server.reruns == []
        assert run_reads(server) == 0

    def test_should_rerun_a_job_in_progress_at_the_stop(
        self, reruns: Reruns, server: Server
    ) -> None:
        server.runs[RUN] = run()
        step(reruns, state="running", now=NOW - 5 * sy.TimeSpan.SECOND, ended=None)
        step(reruns, ended=None)
        assert server.reruns == [RUN]

    def test_should_read_a_waiting_run_once_per_interval(
        self, reruns: Reruns, server: Server
    ) -> None:
        server.runs[RUN] = run(status="in_progress")
        step(reruns)
        step(reruns, now=NOW + 30 * sy.TimeSpan.SECOND)
        assert run_reads(server) == 1

    @pytest.mark.parametrize("code", [401, 429, 502])
    def test_should_rerun_again_after_a_failed_rerun(
        self, reruns: Reruns, server: Server, code: int
    ) -> None:
        server.runs[RUN] = run()
        server.failures[RERUN] = code
        step(reruns)
        assert server.reruns == []
        step(reruns, now=NOW + CHECK_INTERVAL)
        step(reruns, now=NOW + 2 * CHECK_INTERVAL)
        assert server.reruns == [RUN]

    @pytest.mark.parametrize("code", [403, 404, 422])
    def test_should_not_rerun_again_after_a_refused_rerun(
        self, reruns: Reruns, server: Server, code: int
    ) -> None:
        server.runs[RUN] = run()
        server.failures[RERUN] = code
        step(reruns)
        step(reruns, now=NOW + CHECK_INTERVAL)
        assert server.reruns == []
        assert run_reads(server) == 1

    def test_should_read_the_run_again_after_a_failed_read(
        self, reruns: Reruns, server: Server
    ) -> None:
        server.runs[RUN] = run()
        server.failures[f"{API}/repos/{REPO}/actions/runs/{RUN}"] = 502
        step(reruns)
        step(reruns, now=NOW + CHECK_INTERVAL)
        assert server.reruns == [RUN]


class TestRestart:
    """Tests for keeping the waiting runs across a restart of the controller."""

    def test_should_rerun_a_run_that_waited_before_a_restart(
        self, client: Client, server: Server, state: Path
    ) -> None:
        server.runs[RUN] = run(status="in_progress")
        step(create(client, server, state))
        server.runs[RUN] = run()
        create(client, server, state).step(
            cut={}, states={}, found_at=NOW, commanded={}, now=NOW + sy.TimeSpan.HOUR
        )
        assert server.reruns == [RUN]

    def test_should_forget_a_run_once_it_is_rerun(
        self, client: Client, server: Server, state: Path
    ) -> None:
        server.runs[RUN] = run()
        step(create(client, server, state))
        create(client, server, state).step(
            cut={}, states={}, found_at=NOW, commanded={}, now=NOW + sy.TimeSpan.HOUR
        )
        assert server.reruns == [RUN]

    def test_should_start_empty_without_a_file(
        self, reruns: Reruns, server: Server
    ) -> None:
        reruns.step(cut={}, states={}, found_at=NOW, commanded={}, now=NOW)
        assert server.requests == []
