#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import tempfile
from collections.abc import Iterator
from pathlib import Path

import pytest
import synnax as sy

from aws import AWS
from common import BUSY, IDLE, Channels, channel_name
from conftest import ChannelStore, Client, Clock, Server, disabled_log, github
from controller import (
    EC2_TIME,
    FAILED_POLLS,
    GH_TIME,
    HEARTBEAT,
    Controller,
    Health,
    Toggle,
    main,
    scaled_states,
    wait_for_cmds,
)
from cost import FETCHED, QUERY_TIME, RATE, Cost
from fail_fast import FailFast
from gate import Gate
from heartbeat import Heartbeat
from jobs import Jobs
from log import Log
from publisher import ANCHOR
from registry import RunnerRegistry, known_runners
from reruns import Reruns
from scaler import SCALER_CMD, Scaler
from subscription import Subscription
from test_cost import Account
from test_jobs import Held, Responses, delivery, job, runs
from test_scaler import scaler as create_scaler
from test_seats import CLAUDE, CLAUDE_2, Instances, seat, seats
from webhook import Webhook


class TestWaitForCmds:
    """Tests for reading the switches between polls."""

    def test_should_read_switches_when_no_time_remains(self, client: Client) -> None:
        channels = Channels(client=client, enabled=False)
        scaler = create_scaler(client)
        beat = Heartbeat(
            client=client,
            channels=channels,
            name="enabled",
            value=lambda: scaler.enabled,
        )
        toggles: dict[str, Toggle] = {SCALER_CMD: (scaler, beat, "scaler")}
        client.streamed.append({SCALER_CMD: [False]})
        commands = Subscription(client=client, name="switches", channels=[SCALER_CMD])
        wait_for_cmds(commands, remaining=-sy.TimeSpan.SECOND, toggles=toggles)
        beat.stop()
        assert not scaler.enabled


class TestHealth:
    """Tests for the poll health behind the controller heartbeat."""

    def test_should_stay_healthy_below_the_failure_limit(self) -> None:
        health = Health()
        for _ in range(FAILED_POLLS - 1):
            health.record(failed=True)
        assert health.healthy()

    def test_should_turn_unhealthy_at_the_failure_limit(self) -> None:
        health = Health()
        for _ in range(FAILED_POLLS):
            health.record(failed=True)
        assert not health.healthy()

    def test_should_count_only_consecutive_failures(self) -> None:
        health = Health()
        for _ in range(FAILED_POLLS - 1):
            health.record(failed=True)
        health.record(failed=False)
        health.record(failed=True)
        assert health.healthy()

    def test_should_recover_after_a_successful_poll(self) -> None:
        health = Health()
        for _ in range(FAILED_POLLS):
            health.record(failed=True)
        health.record(failed=False)
        assert health.healthy()


@pytest.fixture
def webhook() -> Iterator[Webhook]:
    w = Webhook(secret="secret", port=0)
    yield w
    w.close()


class TestStartSeats:
    """Tests for starting seats from the jobs the controller holds."""

    def controller(
        self, client: Client, *, aws: Instances, webhook: Webhook, gate: bool
    ) -> Controller:
        channels = Channels(client=client, enabled=False)
        log = Log(client=client, channels=channels, channel="log")
        gh = Responses(
            {
                "/actions/runs?status=queued&per_page=100&page=1": runs(7),
                "/actions/runs?status=in_progress&per_page=100&page=1": runs(),
                "/actions/runs/7/jobs?per_page=100&page=1": {
                    "jobs": [
                        {
                            "id": 1,
                            "status": "queued",
                            "labels": ["self-hosted", "agent-claude"],
                            "created_at": "2026-11-11T00:00:00Z",
                        }
                    ]
                },
            }
        )
        jobs = Jobs(github=gh, log=log, pool=Held())
        jobs.resync(sy.TimeStamp.now())
        g = Gate(client=client, channels=channels, log=log, enabled=gate)
        real = AWS()
        return Controller(
            client=client,
            channels=channels,
            github=gh,
            aws=real,
            runners=RunnerRegistry(),
            jobs=jobs,
            cost=Cost(log=log, aws=real),
            scaler=Scaler(
                client=client,
                cooldown=sy.TimeSpan(0),
                boot_grace=sy.TimeSpan(0),
                log=log,
                gate=g,
                github=github(Server(Clock())),
            ),
            seats=seats(client, aws),
            gate=g,
            log=log,
            webhook=webhook,
            reruns=Reruns(
                github=gh, log=log, path=Path(tempfile.mkdtemp()) / "reruns.json"
            ),
            fail_fast=FailFast(github=gh, log=log),
        )

    def test_should_start_another_seat_for_a_job_stuck_beside_a_busy_one(
        self, client: Client, webhook: Webhook
    ) -> None:
        aws = Instances()
        c = self.controller(client, aws=aws, webhook=webhook, gate=True)
        found = {
            CLAUDE: seat("running"),
            CLAUDE_2: seat("stopped", name="host-agent-2"),
        }
        c.start_seats(found)
        assert aws.started == [CLAUDE_2]

    def test_should_hold_the_start_while_the_gate_is_closed(
        self, client: Client, webhook: Webhook
    ) -> None:
        aws = Instances()
        c = self.controller(client, aws=aws, webhook=webhook, gate=False)
        found = {
            CLAUDE: seat("running"),
            CLAUDE_2: seat("stopped", name="host-agent-2"),
        }
        c.start_seats(found)
        assert aws.started == []


RUNNER = "ubuntu-build-bot-i-0aaa"


class Fleet(AWS):
    """Stands in for AWS with the one running instance of RUNNER."""

    def instances(self) -> dict[str, dict]:
        return {
            "i-0aaa": {
                "region": "us-east-2",
                "state": "running",
                "running": True,
                "launched": sy.TimeStamp.now() - sy.TimeSpan.MINUTE,
                "tags": {},
            }
        }


def bot(state: str) -> dict:
    return {
        "region": "us-east-2",
        "state": state,
        "running": state == "running",
        "launched": sy.TimeStamp.now() - sy.TimeSpan.HOUR,
        "tags": {"RunnerOS": "ubuntu"},
    }


class TestCycle:
    """Tests for what one poll writes to the Core."""

    @pytest.fixture
    def listed(self) -> dict:
        """RUNNER as GitHub lists it, online and idle."""
        return {
            "name": RUNNER,
            "status": "online",
            "busy": False,
            "labels": [{"name": "ubuntu-build-bot"}],
        }

    @pytest.fixture
    def gh(self, listed: dict) -> Responses:
        return Responses(
            {
                "/actions/runners?per_page=100&page=1": {"runners": [listed]},
                "/actions/runs?status=queued&per_page=100&page=1": runs(),
                "/actions/runs?status=in_progress&per_page=100&page=1": runs(),
            }
        )

    @pytest.fixture
    def controller(
        self, client: Client, webhook: Webhook, gh: Responses, tmp_path: Path
    ) -> Iterator[Controller]:
        log = disabled_log(client)
        channels = Channels(client=client, enabled=True)
        gate = Gate(client=client, channels=channels, log=log)
        cost = Cost(log=log, aws=Account())
        # A fetch just ran, so the poll writes only the live frame.
        cost.attempted = sy.TimeStamp.now()
        cost.latest = {FETCHED: int(cost.attempted)}
        cost.priced = {RUNNER: ("i-0aaa", 0.5, 0.1)}
        c = Controller(
            client=client,
            channels=channels,
            github=gh,
            aws=Fleet(),
            runners=RunnerRegistry(tmp_path / "registry.json"),
            jobs=Jobs(github=gh, log=log, pool=Held()),
            cost=cost,
            scaler=Scaler(
                client=client,
                cooldown=sy.TimeSpan.HOUR,
                boot_grace=sy.TimeSpan.HOUR,
                log=log,
                gate=gate,
                github=gh,
            ),
            seats=seats(client, Instances()),
            gate=gate,
            log=log,
            webhook=webhook,
            reruns=Reruns(github=gh, log=log, path=tmp_path / "reruns.json"),
            fail_fast=FailFast(github=gh, log=log),
        )
        yield c
        c.close()

    def test_should_create_each_channel_on_the_index_of_its_group(
        self, client: Client, controller: Controller
    ) -> None:
        controller.cycle(sy.Timer())
        stored = client.channels.stored
        for name, time in (
            (channel_name("gh", runner=RUNNER), GH_TIME),
            (channel_name("ec2", runner=RUNNER), EC2_TIME),
            (channel_name(RATE, runner=RUNNER), QUERY_TIME),
            (
                channel_name("gh_cmd", runner=RUNNER),
                f"{channel_name('gh_cmd', runner=RUNNER)}_time",
            ),
        ):
            assert stored[time].is_index
            assert stored[name].index == stored[time].key

    @pytest.fixture
    def failed(self) -> dict:
        """The failed job of a merge group's CI run."""
        return delivery("completed", id=1)["workflow_job"] | {
            "status": "completed",
            "conclusion": "failure",
            "head_branch": "gh-readonly-queue/main/pr-42-39bcfc9",
            "head_sha": "39bcfc9",
            "run_attempt": 1,
            "labels": ["ubuntu-latest"],
            "created_at": "2026-11-11T00:00:00Z",
            "started_at": "2026-11-11T00:01:00Z",
            "completed_at": "2026-11-11T00:02:00Z",
        }

    @pytest.fixture
    def actions(self, client: Client, controller: Controller, failed: dict) -> Server:
        """GitHub as the controller's fail fast sees it, with the run in progress."""
        s = Server(Clock())
        s.heads[failed["head_branch"]] = failed["head_sha"]
        s.runs[7] = {"status": "in_progress", "run_attempt": 1}
        controller.fail_fast = FailFast(github=github(s), log=disabled_log(client))
        return s

    def test_should_cancel_a_merge_group_run_whose_failure_a_queue_read_found(
        self, controller: Controller, gh: Responses, failed: dict, actions: Server
    ) -> None:
        gh.responses["/actions/runs?status=in_progress&per_page=100&page=1"] = runs(7)
        gh.responses["/actions/runs/7/jobs?per_page=100&page=1"] = {"jobs": [failed]}
        controller.cycle(sy.Timer())
        assert actions.cancels == [7]

    def test_should_cancel_a_failed_merge_group_run_in_a_cycle_that_fails(
        self,
        controller: Controller,
        webhook: Webhook,
        failed: dict,
        actions: Server,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        def step(**_: object) -> None:
            raise TimeoutError

        monkeypatch.setattr(controller.scaler, "step", step)
        payload = {"action": "completed", "workflow_job": failed}
        webhook.enqueue(json.dumps(payload).encode())
        with pytest.raises(TimeoutError):
            controller.cycle(sy.Timer())
        assert actions.cancels == [7]

    def test_should_write_the_state_of_each_runner_with_its_time(
        self, client: Client, controller: Controller
    ) -> None:
        controller.cycle(sy.Timer())
        gh = channel_name("gh", runner=RUNNER)
        (frame,) = [f for f in client.frames if gh in f]
        assert frame[gh] == IDLE
        assert frame[channel_name("ec2", runner=RUNNER)]
        assert frame[channel_name(RATE, runner=RUNNER)] == pytest.approx(0.6)
        assert frame[GH_TIME] == frame[EC2_TIME] == frame[QUERY_TIME]

    def test_should_write_only_the_state_that_changed(
        self, client: Client, controller: Controller, listed: dict
    ) -> None:
        controller.cycle(sy.Timer())
        listed["busy"] = True
        controller.cycle(sy.Timer())
        gh = channel_name("gh", runner=RUNNER)
        _, frame = [f for f in client.frames if gh in f]
        assert frame.keys() == {GH_TIME, gh}
        assert frame[gh] == [IDLE, BUSY]
        before, now = frame[GH_TIME]
        assert now - before == ANCHOR

    def test_should_write_the_state_again_after_a_failed_write(
        self, client: Client, controller: Controller
    ) -> None:
        client.failing = True
        controller.cycle(sy.Timer())
        assert client.written(channel_name("gh", runner=RUNNER)) == []
        client.failing = False
        controller.cycle(sy.Timer())
        assert client.written(channel_name("gh", runner=RUNNER)) == [IDLE]
        assert len(client.written(channel_name(RATE, runner=RUNNER))) == 1

    def test_should_scale_the_others_when_a_name_matches_two_instances(
        self,
        client: Client,
        controller: Controller,
        gh: Responses,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        found = {
            "i-0aaa1": bot("running"),
            "i-0aaa2": bot("stopped"),
            "i-0bbb1": bot("stopped"),
        }
        monkeypatch.setattr(controller.aws, "instances", lambda: found)
        other = "ubuntu-build-bot-i-0bbb"
        controller.runners.add({other: {"ubuntu-build-bot"}}, found=found)
        waiting = [job(i, status="queued") for i in (1, 2)]
        for j in waiting:
            j["labels"] = ["ubuntu-build-bot"]
        gh.responses["/actions/runs?status=queued&per_page=100&page=1"] = runs(7)
        gh.responses["/actions/runs/7/jobs?per_page=100&page=1"] = {"jobs": waiting}
        controller.cycle(sy.Timer())
        assert client.written(channel_name("ec2_cmd", runner=other)) == [True]
        assert client.written(channel_name("ec2_cmd", runner=RUNNER)) == []
        assert client.written(channel_name("gh", runner=RUNNER)) == [IDLE]

    def test_should_log_a_clash_once_each_time_it_starts(
        self,
        client: Client,
        controller: Controller,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        found: dict[str, dict] = {}
        monkeypatch.setattr(controller.aws, "instances", lambda: found)

        def clashes_after_poll(*running: str) -> int:
            found.clear()
            found.update({iid: bot("running") for iid in running})
            controller.cycle(sy.Timer())
            lines = [str(line) for line in client.written("log")]
            return sum(f"{RUNNER} matches more than one" in line for line in lines)

        assert clashes_after_poll("i-0aaa1", "i-0aaa2") == 1
        assert clashes_after_poll("i-0aaa1", "i-0aaa2") == 1
        assert clashes_after_poll("i-0aaa1") == 1
        assert clashes_after_poll("i-0aaa1", "i-0aaa2") == 2


class TestScaledStates:
    """Tests for the instance states that the reruns judge."""

    def test_should_give_the_state_of_each_scaled_runner(self) -> None:
        found = {"i-0aaa": {"state": "stopping"}, "i-0bbb": {"state": "running"}}
        labels = {
            "ubuntu-build-bot-i-0aaa": {"ubuntu-build-bot"},
            "ubuntu-build-bot-i-0bbb": {"ubuntu-build-bot"},
        }
        assert scaled_states(set(labels), labels=labels, found=found) == {
            "ubuntu-build-bot-i-0aaa": "stopping",
            "ubuntu-build-bot-i-0bbb": "running",
        }

    def test_should_leave_out_a_runner_outside_a_scaled_pool(self) -> None:
        found = {"i-0aaa": {"state": "stopping"}}
        labels = {"agent-claude-i-0aaa": {"agent-claude"}}
        assert scaled_states(set(labels), labels=labels, found=found) == {}


class Listed(ChannelStore):
    """Lists no channel of an instance type."""

    def retrieve(self, channels: list[str], /) -> list[sy.Channel]:
        return []


class Core(Client):
    """Records the channels that each read of last samples asks for."""

    def __init__(self) -> None:
        super().__init__()
        self.channels: Listed = Listed()
        self.asked: list[str] = []

    def read_latest(self, names: list[str]) -> dict:
        self.asked += names
        return super().read_latest(names)


class Interrupted(Fleet):
    """Presses Ctrl+C at the second read of the instances, which the first poll does."""

    def __init__(self) -> None:
        super().__init__()
        self.reads = 0

    def instances(self) -> dict[str, dict]:
        self.reads += 1
        if self.reads > 1:
            raise KeyboardInterrupt
        return super().instances()


class TestMain:
    """Tests for the process from its start to Ctrl+C."""

    @pytest.mark.usefixtures("interrupts")
    def test_should_know_the_listed_runners_before_the_first_poll(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, github_app: Server
    ) -> None:
        github_app.registered[RUNNER] = 1
        monkeypatch.setenv("GH_WEBHOOK_SECRET", "secret")
        monkeypatch.setattr("sys.argv", ["controller.py", "--webhook-port", "0"])
        client = Core()
        aws = Interrupted()
        role = {"Role": {"RoleId": "role-1"}}
        monkeypatch.setattr(aws.iam, "get_role", lambda **_: role)
        registry = tmp_path / "registry.json"
        with pytest.raises(KeyboardInterrupt):
            main(
                connect=lambda args, store: client,
                create_aws=lambda: aws,
                send=github_app,
                registry=registry,
                reruns=tmp_path / "reruns.json",
            )
        assert known_runners(registry) == {RUNNER}
        # The rates of a restart come from the last cost of each known runner.
        assert channel_name(RATE, runner=RUNNER) in client.asked
        assert client.written(HEARTBEAT)[-1] is False
        assert client.closed == 1
