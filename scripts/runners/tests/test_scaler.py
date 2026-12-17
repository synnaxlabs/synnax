#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import urllib.error
from pathlib import Path
from typing import Any

import pytest
import synnax as sy

from common import BUSY, IDLE, OFFLINE, RECOMMAND_DELAY, Channels, channel_name
from conftest import Client, Clock, Server, Writer, github
from controller import fleet_status
from gate import Gate
from github import API, REPO
from log import Log
from publisher import OPEN_LEEWAY
from registry import RunnerRegistry
from scaler import START_GRACE, Scaler
from test_jobs import Responses, jobs, queued

POOL = "ubuntu-build-bot"
LABELS = {"self-hosted", POOL}
A = "ubuntu-build-bot-i-0aaa"
B = "ubuntu-build-bot-i-0bbb"
LONG_AGO = sy.TimeStamp.now() - sy.TimeSpan.HOUR
NO_COOLDOWN = sy.TimeSpan(0)
CPP_POOL = "ubuntu-cpp-bot"
CPP_LABELS = {"self-hosted", CPP_POOL}
# A build bot that also takes C++ jobs.
BOTH = LABELS | {CPP_POOL}
C = "ubuntu-cpp-bot-i-0ccc"
DRIVER_POOL = "ubuntu-driver-bot"
# A C++ bot, which also takes the Driver jobs.
CPP_DRIVER = CPP_LABELS | {DRIVER_POOL}


def instance(state: str) -> dict:
    return {"state": state, "running": state == "running", "launched": LONG_AGO}


def idle_poll() -> dict[str, Any]:
    """Returns the poll of runner A alone on a running instance, with no queued jobs.
    The caller adds the status of A."""
    return {
        "known": {A},
        "labels": {A: LABELS},
        "queued": {},
        "found": {"i-0aaa": instance("running")},
        "running": set(),
    }


def offline_pair_step(
    s: Scaler,
    found: dict,
    queued: dict[str, int] | None = None,
    due: dict[str, int] | None = None,
) -> set[str]:
    """Steps s with runners A and B known and offline, on the instances in found, with
    one queued job unless queued says otherwise, and every queued job due unless due
    says otherwise."""
    return s.step(
        known={A, B},
        status={A: OFFLINE, B: OFFLINE},
        labels={A: LABELS, B: LABELS},
        queued={POOL: 1} if queued is None else queued,
        due=due,
        found=found,
        running=set(),
    )


def scaler(
    client: Client,
    *,
    cooldown: sy.TimeSpan = NO_COOLDOWN,
    server: Server | None = None,
) -> Scaler:
    channels = Channels(client=client, enabled=False)
    return Scaler(
        client=client,
        cooldown=cooldown,
        boot_grace=sy.TimeSpan.MINUTE * 2,
        log=Log(client=client, channels=channels, channel="log"),
        gate=Gate(
            client=client,
            channels=channels,
            log=Log(client=client, channels=channels, channel="gh_log"),
        ),
        github=github(server or Server(Clock())),
    )


def cycle(s: Scaler, **poll: Any) -> set[str]:
    """One controller poll: the gate steps, then the scaler."""
    s.gate.step(poll["known"])
    return s.step(**poll)


def runner_commands(client: Client, runner: str = A) -> list[object]:
    return client.written(channel_name("gh_cmd", runner=runner))


def instance_commands(client: Client, runner: str = A) -> list[object]:
    return client.written(channel_name("ec2_cmd", runner=runner))


def started(client: Client) -> list[str]:
    return [
        r
        for r in (A, B)
        for v in client.written(channel_name("ec2_cmd", runner=r))
        if v is True
    ]


class TestScaler:
    """Tests for starting and stopping instances to meet demand."""

    def test_should_start_one_instance_per_queued_job(self, client: Client) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        offline_pair_step(s, found)
        assert started(client) == [A]

    def test_should_start_no_instance_for_a_job_inside_the_start_grace(
        self, client: Client
    ) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        j = jobs(Responses({}), client=client)
        now = sy.TimeStamp.now()
        created = (now - START_GRACE + sy.TimeSpan.SECOND).datetime()
        j.apply([queued(1, labels=sorted(LABELS), created=created.isoformat())])
        due = j.counts(now=now, waited=START_GRACE)
        offline_pair_step(s, found, queued=j.counts(), due=due)
        assert started(client) == []
        later = now + 2 * sy.TimeSpan.SECOND
        due = j.counts(now=later, waited=START_GRACE)
        offline_pair_step(s, found, queued=j.counts(), due=due)
        assert started(client) == [A]

    def test_should_count_a_commanded_instance_before_it_moves(
        self, client: Client
    ) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        offline_pair_step(s, found)
        offline_pair_step(s, found)
        assert started(client) == [A]

    def test_should_start_on_demand_instances_before_spot_ones(
        self, client: Client
    ) -> None:
        s = scaler(client)
        spot = instance("stopped") | {"spot": True}
        found = {"i-0aaa": spot, "i-0bbb": instance("stopped")}
        offline_pair_step(s, found)
        assert started(client) == [B]

    def test_should_not_count_a_runner_that_went_offline_after_it_came_online(
        self, client: Client
    ) -> None:
        s = scaler(client)
        at = sy.TimeStamp.now() - 2 * RECOMMAND_DELAY
        s.commander.commanded[A] = (at, True)
        s.online[A] = at
        up = instance("running") | {"launched": sy.TimeStamp.now()}
        offline_pair_step(s, {"i-0aaa": up, "i-0bbb": instance("stopped")})
        assert started(client) == [B]

    def test_should_count_a_runner_still_booting_after_its_start(
        self, client: Client
    ) -> None:
        s = scaler(client)
        s.commander.commanded[A] = (sy.TimeStamp.now() - 2 * RECOMMAND_DELAY, True)
        up = instance("running") | {"launched": sy.TimeStamp.now()}
        offline_pair_step(s, {"i-0aaa": up, "i-0bbb": instance("stopped")})
        assert started(client) == []

    def test_should_start_a_spot_instance_for_the_overflow(
        self, client: Client
    ) -> None:
        s = scaler(client)
        spot = instance("stopped") | {"spot": True}
        found = {"i-0aaa": spot, "i-0bbb": instance("stopped")}
        offline_pair_step(s, found, queued={POOL: 2})
        assert sorted(started(client)) == [A, B]

    def test_should_skip_an_instance_still_stopped_after_its_start(
        self, client: Client
    ) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        s.commander.commanded[A] = (sy.TimeStamp.now() - 2 * RECOMMAND_DELAY, True)
        offline_pair_step(s, found)
        assert started(client) == [B]

    def test_should_hold_a_failed_start_until_the_hold_ends(
        self, client: Client
    ) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped")}
        s.commander.commanded[A] = (sy.TimeStamp.now() - 2 * RECOMMAND_DELAY, True)
        offline_pair_step(s, found)
        offline_pair_step(s, found)
        assert started(client) == []

    def test_should_start_a_held_instance_once_the_hold_ends(
        self, client: Client
    ) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped")}
        s.commander.commanded[A] = (LONG_AGO, True)
        s.held[A] = (LONG_AGO, sy.TimeStamp.now() - sy.TimeSpan.SECOND)
        offline_pair_step(s, found)
        assert started(client) == [A]

    def test_should_log_a_runner_stopped_outside_the_scaler(
        self, client: Client
    ) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        at = sy.TimeStamp.now() - sy.TimeSpan.HOUR
        s.commander.commanded[A] = (at, True)
        s.online[A] = at
        offline_pair_step(s, found)
        assert started(client) == [B]
        logged = [str(f) for f in client.written("log")]
        assert any("stopped outside the scaler" in f for f in logged)

    def test_should_not_hold_an_instance_the_scaler_stopped(
        self, client: Client
    ) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        s.commander.commanded[A] = (sy.TimeStamp.now() - 2 * RECOMMAND_DELAY, False)
        offline_pair_step(s, found)
        assert started(client) == [A]

    def test_should_count_booting_instances_toward_demand(self, client: Client) -> None:
        s = scaler(client)
        booting = instance("running") | {"launched": sy.TimeStamp.now()}
        found = {"i-0aaa": booting, "i-0bbb": instance("stopped")}
        offline_pair_step(s, found)
        assert started(client) == []

    def test_should_return_the_booting_runners(self, client: Client) -> None:
        s = scaler(client)
        booting = instance("running") | {"launched": sy.TimeStamp.now()}
        found = {"i-0aaa": booting, "i-0bbb": instance("stopped")}
        assert offline_pair_step(s, found, queued={}) == {A}

    def test_should_ignore_the_queue_of_an_unscaled_pool(self, client: Client) -> None:
        s = scaler(client)
        s.step(
            known={A},
            status={A: OFFLINE},
            labels={A: LABELS},
            queued={"macos-build-bot": 2},
            found={"i-0aaa": instance("stopped")},
            running=set(),
        )
        assert started(client) == []
        assert client.written("log") == []

    def test_should_drain_idle_runners_once_the_queue_is_empty(
        self, client: Client
    ) -> None:
        s = scaler(client)
        cycle(s, status={A: IDLE}, **idle_poll())
        assert runner_commands(client) == [True, False]
        assert instance_commands(client) == []

    def test_should_stop_the_instance_of_a_drained_runner_once_it_is_offline(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll = idle_poll()
        cycle(s, status={A: IDLE}, **poll)
        cycle(s, status={A: IDLE}, **poll)
        assert instance_commands(client) == []
        cycle(s, status={A: OFFLINE}, **poll)
        assert runner_commands(client) == [True, False]
        assert instance_commands(client) == [False]

    def test_should_delete_the_registration_before_the_drain(
        self, client: Client
    ) -> None:
        server = Server(Clock())
        server.registered[A] = 7
        s = scaler(client, server=server)
        poll = idle_poll()
        cycle(s, status={A: IDLE}, **poll)
        assert server.registered == {}
        assert runner_commands(client) == [True, False]
        cycle(s, status={A: OFFLINE}, **poll)
        assert instance_commands(client) == [False]

    def test_should_not_drain_the_runner_github_has_a_job_for(
        self, client: Client
    ) -> None:
        server = Server(Clock())
        server.registered[A] = 7
        server.busy.add(A)
        s = scaler(client, cooldown=sy.TimeSpan.HOUR, server=server)
        poll = idle_poll()
        s.idle_since[A] = LONG_AGO
        cycle(s, status={A: IDLE}, **poll)
        cycle(s, status={A: IDLE}, **poll)
        assert runner_commands(client) == [True]
        assert instance_commands(client) == []
        assert server.deletes() == [f"{API}/repos/{REPO}/actions/runners/7"]
        assert len(client.written("log")) == 1

    def test_should_start_a_drained_runner_github_has_a_job_for(
        self, client: Client
    ) -> None:
        server = Server(Clock())
        server.registered[A] = 7
        s = scaler(client, cooldown=sy.TimeSpan.HOUR, server=server)
        poll = idle_poll()
        s.idle_since[A] = LONG_AGO
        cycle(s, status={A: IDLE}, **poll)
        # The runner registered again and took a job before it stopped.
        server.registered[A] = 8
        server.busy.add(A)
        cycle(s, status={A: OFFLINE}, **poll)
        cycle(s, status={A: OFFLINE}, **poll)
        assert runner_commands(client) == [True, False, True]
        assert instance_commands(client) == []

    def test_should_start_a_deleted_runner_from_its_stored_labels(
        self, client: Client, tmp_path: Path
    ) -> None:
        registry = RunnerRegistry(tmp_path / "registry.json")
        registry.add({A: LABELS})
        gh = github(Server(Clock()))
        listed, seen = gh.runner_status()
        registry.add(seen)
        labels = registry.labels()
        found = {"i-0aaa": instance("stopped")}
        status = fleet_status(listed, labels=labels, found=found)
        assert status == {A: OFFLINE}
        s = scaler(client)
        s.step(
            known=registry.snapshot(),
            status=status,
            labels=labels,
            queued={POOL: 1},
            found=found,
            running=set(),
        )
        assert started(client) == [A]

    def test_should_fail_when_github_refuses_the_delete(self, client: Client) -> None:
        server = Server(Clock())
        server.registered[A] = 7
        s = scaler(client, server=server)
        poll = idle_poll()
        server.failures[f"{API}/repos/{REPO}/actions/runners/7"] = 403
        with pytest.raises(urllib.error.HTTPError):
            cycle(s, status={A: IDLE}, **poll)
        assert runner_commands(client) == [True]

    def test_should_keep_the_instance_of_a_runner_that_took_a_job_after_the_drain(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll: dict[str, Any] = {
            "known": {A},
            "labels": {A: LABELS},
            "queued": {},
            "found": {"i-0aaa": instance("running")},
        }
        cycle(s, status={A: IDLE}, running=set(), **poll)
        cycle(s, status={A: BUSY}, running=set(), **poll)
        cycle(s, status={A: BUSY}, running={A}, **poll)
        assert instance_commands(client) == []

    def test_should_drain_an_offline_runner_before_its_instance_stops(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll = idle_poll() | {"status": {A: OFFLINE}}
        cycle(s, **poll)
        assert instance_commands(client) == []
        cycle(s, **poll)
        assert runner_commands(client) == [True, False]
        assert instance_commands(client) == [False]

    def test_should_start_another_instance_for_a_job_queued_during_a_drain(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll: dict[str, Any] = {
            "known": {A, B},
            "status": {A: IDLE, B: OFFLINE},
            "labels": {A: LABELS, B: LABELS},
            "found": {"i-0aaa": instance("running"), "i-0bbb": instance("stopped")},
            "running": set(),
        }
        cycle(s, queued={}, **poll)
        cycle(s, queued={POOL: 1}, **poll)
        assert started(client) == [B]

    def test_should_stop_a_drained_runner_while_its_pool_has_jobs(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll: dict[str, Any] = {
            "known": {A},
            "labels": {A: LABELS},
            "found": {"i-0aaa": instance("running")},
            "running": set(),
        }
        cycle(s, status={A: IDLE}, queued={}, **poll)
        cycle(s, status={A: OFFLINE}, queued={POOL: 1}, **poll)
        assert instance_commands(client) == [False]

    def test_should_enable_a_drained_runner_once_its_instance_is_stopped(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll: dict[str, Any] = {
            "known": {A},
            "labels": {A: LABELS},
            "queued": {},
            "running": set(),
        }
        up = {"i-0aaa": instance("running")}
        cycle(s, status={A: IDLE}, found=up, **poll)
        cycle(s, status={A: OFFLINE}, found=up, **poll)
        assert runner_commands(client) == [True, False]
        cycle(s, status={A: OFFLINE}, found={"i-0aaa": instance("stopped")}, **poll)
        assert runner_commands(client) == [True, False, True]

    def test_should_leave_a_stopped_runner_drained_while_the_gate_is_closed(
        self, client: Client
    ) -> None:
        s = scaler(client)
        s.gate.enabled = False
        cycle(
            s,
            known={A},
            status={A: OFFLINE},
            labels={A: LABELS},
            queued={},
            found={"i-0aaa": instance("stopped")},
            running=set(),
        )
        assert runner_commands(client) == [False]

    def test_should_keep_idle_runners_of_an_unscaled_pool(self, client: Client) -> None:
        s = scaler(client)
        cycle(
            s,
            known={A},
            status={A: IDLE},
            labels={A: {"self-hosted", "macos-build-bot"}},
            queued={},
            found={"i-0aaa": instance("running")},
            running=set(),
        )
        assert runner_commands(client) == [True]

    def test_should_keep_idle_runners_while_stops_are_held(
        self, client: Client
    ) -> None:
        s = scaler(client)
        cycle(s, status={A: IDLE}, stops=False, **idle_poll())
        assert runner_commands(client) == [True]

    def test_should_keep_idle_runners_while_their_pool_has_jobs(
        self, client: Client
    ) -> None:
        s = scaler(client)
        cycle(s, status={A: IDLE}, **(idle_poll() | {"queued": {POOL: 1}}))
        assert runner_commands(client) == [True]

    def test_should_keep_idle_runners_for_a_job_inside_the_start_grace(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll = idle_poll() | {"queued": {POOL: 1}, "due": {}}
        cycle(s, status={A: IDLE}, **poll)
        assert runner_commands(client) == [True]

    def test_should_keep_runners_with_a_job_in_progress(self, client: Client) -> None:
        s = scaler(client)
        cycle(s, status={A: OFFLINE}, **(idle_poll() | {"running": {A}}))
        assert runner_commands(client) == [True]

    def test_should_clear_the_idle_timer_when_a_job_starts(
        self, client: Client
    ) -> None:
        s = scaler(client, cooldown=sy.TimeSpan.HOUR)
        found = {"i-0aaa": instance("running")}
        s.step(
            known={A},
            status={A: IDLE},
            labels={A: LABELS},
            queued={},
            found=found,
            running=set(),
        )
        assert A in s.idle_since
        s.step(
            known={A},
            status={A: OFFLINE},
            labels={A: LABELS},
            queued={},
            found=found,
            running={A},
        )
        assert A not in s.idle_since

    def test_should_drain_again_a_runner_that_stays_online(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll = idle_poll() | {"status": {A: IDLE}}
        cycle(s, **poll)
        cycle(s, **poll)
        assert runner_commands(client) == [True, False]
        client.elapsed += 2 * RECOMMAND_DELAY
        cycle(s, **poll)
        assert runner_commands(client) == [True, False, False]
        assert instance_commands(client) == []

    def test_should_not_count_a_drained_runner_as_booting(self, client: Client) -> None:
        s = scaler(client)
        young = instance("running") | {"launched": sy.TimeStamp.now()}
        poll: dict[str, Any] = {
            "known": {A, B},
            "labels": {A: LABELS, B: LABELS},
            "found": {"i-0aaa": young, "i-0bbb": instance("stopped")},
            "running": set(),
        }
        cycle(s, status={A: IDLE, B: OFFLINE}, queued={}, **poll)
        cycle(s, status={A: OFFLINE, B: OFFLINE}, queued={POOL: 1}, **poll)
        assert started(client) == [B]
        assert instance_commands(client) == [False]

    def test_should_enable_a_runner_it_drained_when_disabled(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll: dict[str, Any] = {
            "known": {A},
            "labels": {A: LABELS},
            "queued": {},
            "found": {"i-0aaa": instance("running")},
        }
        cycle(s, status={A: IDLE}, running=set(), **poll)
        s.enabled = False
        cycle(s, status={A: BUSY}, running={A}, **poll)
        assert runner_commands(client) == [True, False, True]
        assert instance_commands(client) == []

    def test_should_keep_a_runner_drained_by_hand_while_disabled(
        self, client: Client
    ) -> None:
        s = scaler(client)
        s.enabled = False
        poll: dict[str, Any] = {
            "known": {A},
            "status": {A: OFFLINE},
            "labels": {A: LABELS},
            "queued": {},
            "found": {"i-0aaa": instance("stopped")},
            "running": set(),
        }
        cycle(s, **poll)
        client.streamed.append({channel_name("gh_cmd", runner=A): [False]})
        cycle(s, **poll)
        assert s.drained(A)
        assert runner_commands(client) == [True]

    def test_should_log_a_drain_once_while_disabled(self, client: Client) -> None:
        s = scaler(client)
        s.enabled = False
        poll = idle_poll() | {"status": {A: IDLE}}
        cycle(s, **poll)
        cycle(s, **poll)
        assert runner_commands(client) == [True]
        assert len(client.written("log")) == 1

    def test_should_keep_the_registration_while_disabled(self, client: Client) -> None:
        server = Server(Clock())
        server.registered[A] = 7
        s = scaler(client, server=server)
        poll = idle_poll()
        s.enabled = False
        cycle(s, status={A: IDLE}, **poll)
        cycle(s, status={A: OFFLINE}, **poll)
        assert server.registered == {A: 7}
        assert instance_commands(client) == []

    def test_should_start_an_instance_after_a_slow_writer_close(
        self, client: Client, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        labels = {A: LABELS, B: LABELS}
        s.step(
            known={A},
            status={A: OFFLINE},
            labels=labels,
            queued={},
            found=found,
            running=set(),
        )

        def close(_: Writer) -> None:
            client.elapsed += 2 * OPEN_LEEWAY

        monkeypatch.setattr(Writer, "close", close)
        offline_pair_step(s, found)
        assert started(client) == [A]


class TestScalerBorrow:
    """Tests for starting the instances of another pool whose runners carry the label
    of a pool with every instance up."""

    def step(
        self,
        s: Scaler,
        *,
        queued: dict[str, int],
        status: dict[str, int] | None = None,
        labels: dict[str, set[str]] | None = None,
        found: dict[str, dict] | None = None,
        running: set[str] | None = None,
        due: dict[str, int] | None = None,
    ) -> set[str]:
        """Steps s with C++ runner C busy and build runners A and B stopped."""
        return s.step(
            known={A, B, C},
            due=due,
            status={A: OFFLINE, B: OFFLINE, C: BUSY} | (status or {}),
            labels={A: BOTH, B: BOTH, C: CPP_LABELS} | (labels or {}),
            queued=queued,
            found={
                "i-0aaa": instance("stopped"),
                "i-0bbb": instance("stopped"),
                "i-0ccc": instance("running"),
            }
            | (found or {}),
            running={C} if running is None else running,
        )

    def test_should_start_a_build_bot_for_a_cpp_job_once_the_cpp_pool_is_up(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(s, queued={CPP_POOL: 1})
        assert started(client) == [A]
        assert [
            "Ubuntu C++: 1 jobs queued, 0 runners idle or booting, "
            f"0 instances offline, borrowing {A}"
        ] in client.written("log")

    def test_should_log_the_start_grace_of_a_job_inside_it(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(s, queued={CPP_POOL: 1}, due={})
        assert [
            "Ubuntu C++: 1 jobs queued, 0 runners idle or booting, "
            f"0 instances offline, waiting out the {START_GRACE} start grace"
        ] in client.written("log")

    def test_should_not_borrow_for_a_cpp_job_inside_the_start_grace(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(s, queued={CPP_POOL: 1}, due={})
        assert started(client) == []
        assert not [f for f in client.written("log") if "borrowing" in str(f)]

    def test_should_log_a_borrow_once_while_disabled(self, client: Client) -> None:
        s = scaler(client)
        s.enabled = False
        self.step(s, queued={CPP_POOL: 1})
        self.step(s, queued={CPP_POOL: 1})
        assert started(client) == []
        borrows = [f for f in client.written("log") if "borrowing" in str(f)]
        assert len(borrows) == 1

    def test_should_not_borrow_while_a_cpp_runner_is_drained(
        self, client: Client
    ) -> None:
        s = scaler(client)
        s.gate.commander.commanded[C] = (sy.TimeStamp.now(), False)
        self.step(s, queued={CPP_POOL: 1}, status={C: IDLE}, running=set())
        assert started(client) == []

    def test_should_not_borrow_while_a_cpp_instance_stops(self, client: Client) -> None:
        s = scaler(client)
        self.step(
            s,
            queued={CPP_POOL: 1},
            status={C: OFFLINE},
            found={"i-0ccc": instance("stopping")},
            running=set(),
        )
        assert started(client) == []

    def test_should_not_start_a_cpp_instance_while_a_borrowed_build_bot_boots(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(
            s,
            queued={CPP_POOL: 1},
            status={C: OFFLINE},
            found={"i-0aaa": instance("pending"), "i-0ccc": instance("stopped")},
            running=set(),
        )
        assert started(client) == []
        assert instance_commands(client, C) == []

    def test_should_start_a_build_bot_per_cpp_job(self, client: Client) -> None:
        s = scaler(client)
        self.step(s, queued={CPP_POOL: 5})
        assert started(client) == [A, B]

    def test_should_not_borrow_while_the_cpp_pool_has_a_stopped_instance(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(
            s,
            queued={CPP_POOL: 2},
            status={C: OFFLINE},
            found={"i-0ccc": instance("stopped")},
        )
        assert started(client) == []
        assert instance_commands(client, C) == [True]

    def test_should_not_borrow_a_build_bot_without_the_cpp_label(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(s, queued={CPP_POOL: 1}, labels={A: LABELS, B: LABELS})
        assert started(client) == []

    def test_should_not_borrow_a_held_build_bot(self, client: Client) -> None:
        s = scaler(client)
        s.held[A] = (LONG_AGO, sy.TimeStamp.now() + sy.TimeSpan.HOUR)
        self.step(s, queued={CPP_POOL: 1})
        assert started(client) == [B]

    def test_should_borrow_on_demand_build_bots_before_spot_ones(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(
            s,
            queued={CPP_POOL: 1},
            found={"i-0aaa": instance("stopped") | {"spot": True}},
        )
        assert started(client) == [B]

    def test_should_borrow_while_every_cpp_instance_is_held(
        self, client: Client
    ) -> None:
        s = scaler(client)
        s.held[C] = (LONG_AGO, sy.TimeStamp.now() + sy.TimeSpan.HOUR)
        self.step(
            s,
            queued={CPP_POOL: 1},
            status={C: OFFLINE},
            found={"i-0ccc": instance("stopped")},
            running=set(),
        )
        assert started(client) == [A]
        assert instance_commands(client, C) == []

    def test_should_count_a_borrowed_build_bot_while_it_boots(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(s, queued={CPP_POOL: 1})
        self.step(s, queued={CPP_POOL: 1})
        assert started(client) == [A]

    def test_should_count_an_idle_build_bot_toward_the_cpp_jobs(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(
            s,
            queued={CPP_POOL: 1},
            status={A: IDLE},
            found={"i-0aaa": instance("running")},
        )
        assert started(client) == []

    def test_should_leave_an_idle_build_bot_to_the_build_jobs(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(
            s,
            queued={CPP_POOL: 1, POOL: 1},
            status={A: IDLE},
            found={"i-0aaa": instance("running")},
        )
        assert started(client) == [B]

    def test_should_not_start_one_build_bot_for_both_pools(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(s, queued={CPP_POOL: 1, POOL: 1})
        assert started(client) == [A, B]

    def test_should_keep_an_idle_build_bot_while_cpp_jobs_wait(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll = idle_poll() | {"labels": {A: BOTH}, "queued": {CPP_POOL: 1}}
        cycle(s, status={A: IDLE}, **poll)
        assert runner_commands(client) == [True]


class TestScalerDriver:
    """Tests for the Driver jobs, which only the C++ bots take."""

    def step(
        self,
        s: Scaler,
        *,
        status: dict[str, int] | None = None,
        found: dict[str, dict] | None = None,
    ) -> set[str]:
        """Steps s with one Driver job queued, build runners A and B stopped, and C++
        runner C offline on a stopped instance unless status and found say otherwise."""
        return s.step(
            known={A, B, C},
            status={A: OFFLINE, B: OFFLINE, C: OFFLINE} | (status or {}),
            labels={A: BOTH, B: BOTH, C: CPP_DRIVER},
            queued={DRIVER_POOL: 1},
            found={
                "i-0aaa": instance("stopped"),
                "i-0bbb": instance("stopped"),
                "i-0ccc": instance("stopped"),
            }
            | (found or {}),
            running=set(),
        )

    def test_should_start_a_cpp_bot_for_a_driver_job(self, client: Client) -> None:
        s = scaler(client)
        self.step(s)
        assert instance_commands(client, C) == [True]
        assert started(client) == []
        assert [
            "Ubuntu Driver: 1 jobs queued, 0 runners idle or booting, "
            f"0 instances offline, borrowing {C}"
        ] in client.written("log")

    def test_should_never_start_a_build_bot_for_a_driver_job(
        self, client: Client
    ) -> None:
        s = scaler(client)
        s.held[C] = (LONG_AGO, sy.TimeStamp.now() + sy.TimeSpan.HOUR)
        self.step(s)
        assert started(client) == []
        assert instance_commands(client, C) == []

    def test_should_count_an_idle_cpp_bot_toward_a_driver_job(
        self, client: Client
    ) -> None:
        s = scaler(client)
        self.step(s, status={C: IDLE}, found={"i-0ccc": instance("running")})
        assert instance_commands(client) == []
        assert instance_commands(client, C) == []

    def test_should_keep_an_idle_cpp_bot_while_driver_jobs_wait(
        self, client: Client
    ) -> None:
        s = scaler(client)
        poll: dict[str, Any] = {
            "known": {C},
            "labels": {C: CPP_DRIVER},
            "queued": {DRIVER_POOL: 1},
            "found": {"i-0ccc": instance("running")},
            "running": set(),
        }
        cycle(s, status={C: IDLE}, **poll)
        assert runner_commands(client, C) == [True]


class TestScalerLog:
    """Tests for the lines that let the log measure queue waits per pool."""

    def test_should_name_the_runners_it_starts(self, client: Client) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        offline_pair_step(s, found)
        assert client.written("log")[0] == [
            f"Ubuntu Build: 1 jobs queued, 0 runners idle or booting, "
            f"2 instances offline, starting {A}"
        ]

    def test_should_log_none_to_start_with_no_stopped_instance(
        self, client: Client
    ) -> None:
        s = scaler(client)
        s.step(
            known={A},
            status={A: BUSY},
            labels={A: LABELS},
            queued={POOL: 1},
            found={"i-0aaa": instance("running")},
            running={A},
        )
        assert client.written("log") == [
            [
                "Ubuntu Build: 1 jobs queued, 0 runners idle or booting, "
                "0 instances offline, none to start"
            ]
        ]

    def test_should_log_when_the_queue_empties(self, client: Client) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        offline_pair_step(s, found)
        offline_pair_step(s, found, queued={})
        assert client.written("log")[-1] == ["Ubuntu Build: 0 jobs queued"]

    def test_should_log_a_started_runner_once_it_is_online(
        self, client: Client
    ) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        offline_pair_step(s, found)
        found["i-0aaa"] = instance("running")
        client.elapsed += 30 * sy.TimeSpan.SECOND
        for _ in range(2):
            s.step(
                known={A, B},
                status={A: IDLE, B: OFFLINE},
                labels={A: LABELS, B: LABELS},
                queued={POOL: 1},
                found=found,
                running=set(),
            )
        online = [f for f in client.written("log") if "online" in str(f)]
        assert online == [[f"{A} online 30s after its start"]]

    def test_should_log_none_needed_when_runners_cover_the_queue(
        self, client: Client
    ) -> None:
        s = scaler(client)
        s.step(
            known={A, B},
            status={A: IDLE, B: OFFLINE},
            labels={A: LABELS, B: LABELS},
            queued={POOL: 1},
            found={"i-0aaa": instance("running"), "i-0bbb": instance("stopped")},
            running=set(),
        )
        assert client.written("log")[-1] == [
            "Ubuntu Build: 1 jobs queued, 1 runners idle or booting, "
            "1 instances offline, none needed"
        ]

    def test_should_log_none_ready_to_start_while_a_stop_settles(
        self, client: Client
    ) -> None:
        s = scaler(client)
        s.commander.commanded[A] = (sy.TimeStamp.now(), False)
        s.step(
            known={A},
            status={A: OFFLINE},
            labels={A: LABELS},
            queued={POOL: 1},
            found={"i-0aaa": instance("stopped")},
            running=set(),
        )
        assert started(client) == []
        assert client.written("log")[-1] == [
            "Ubuntu Build: 1 jobs queued, 0 runners idle or booting, "
            "1 instances offline, none ready to start"
        ]

    def test_should_not_end_the_queue_while_the_gate_is_closed(
        self, client: Client
    ) -> None:
        s = scaler(client)
        found = {"i-0aaa": instance("stopped"), "i-0bbb": instance("stopped")}
        offline_pair_step(s, found)
        s.gate.enabled = False
        offline_pair_step(s, found, queued={})
        assert all("0 jobs queued" not in str(f) for f in client.written("log"))
