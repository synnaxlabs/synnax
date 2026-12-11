#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import os
import sys
import time
from collections.abc import Callable, Iterator
from pathlib import Path
from typing import Any

import pytest

from agent import pr_board, pr_events, pr_watch
from agent.fleet import Fleet
from agent.pr_watch import Supervisor, Watcher

FIXTURE = Path(__file__).parent / "fixtures" / "pr_board" / "fetch.json"
URL = "https://github.com/synnaxlabs/synnax/pull/"

# A fake `gh event`: subscriptions live in state.json next to it, and each listener
# prints a status line, then the events state.json holds for its subscription, then
# waits to be stopped.
FAKE = """
import json, sys, time
from pathlib import Path

state_path = Path(__file__).with_name("state.json")
state = json.loads(state_path.read_text())
args = sys.argv[1:]
with Path(__file__).with_name("calls.jsonl").open("a") as calls:
    calls.write(json.dumps(args) + "\\n")
if args[:2] == ["event", "subscription"]:
    command = args[2]
    if command == "list":
        print(json.dumps(state["subs"]))
    elif command == "create":
        url = args[args.index("--resource") + 1]
        if state.get("refuse"):
            sys.exit(state["refuse"])
        if url in state.get("refuse_urls", []):
            sys.exit(f"no pull request at {url}")
        events = args[args.index("--event") + 1].split(",")
        state["next"] = state.get("next", 0) + 1
        id = f"sub_new{state['next']}"
        state["subs"].append({"id": id, "resourceUrl": url, "eventTypes": events,
                              "expiresAt": "2099-01-01T00:00:00Z"})
        state_path.write_text(json.dumps(state))
        print(id)
    elif command == "delete":
        if state.get("fail_delete"):
            sys.exit("connection reset")
        state["subs"] = [s for s in state["subs"] if s["id"] != args[3]]
        state_path.write_text(json.dumps(state))
elif args[:2] == ["event", "listen"]:
    id = args[args.index("--subscription") + 1]
    print("Listening for events", file=sys.stderr, flush=True)
    for event in state.get("events", {}).get(id, []):
        print(event, flush=True)
    time.sleep(60)
"""


class FakeGitHub:
    """A fake `gh` on the PATH for the event subscription commands."""

    def __init__(self, path: Path) -> None:
        self.dir = path / "gh-bin"
        self.dir.mkdir()
        gh = self.dir / "gh"
        gh.write_text(f"#!{sys.executable}\n{FAKE}")
        gh.chmod(0o755)
        self.state({"subs": []})
        (self.dir / "calls.jsonl").touch()

    def state(self, state: dict[str, Any]) -> None:
        (self.dir / "state.json").write_text(json.dumps(state))

    def subs(self) -> list[dict[str, Any]]:
        subs: list[dict[str, Any]] = json.loads((self.dir / "state.json").read_text())[
            "subs"
        ]
        return subs

    def calls(self, command: str) -> list[list[str]]:
        lines = (self.dir / "calls.jsonl").read_text().splitlines()
        return [c for c in map(json.loads, lines) if command in c]


@pytest.fixture
def gh(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> FakeGitHub:
    fake = FakeGitHub(tmp_path)
    monkeypatch.setenv("PATH", f"{fake.dir}:{os.environ['PATH']}")
    return fake


def sub(n: int, id: str, expires: str = "2099-01-01T00:00:00Z") -> dict[str, Any]:
    return {
        "id": id,
        "resourceUrl": f"{URL}{n}",
        "eventTypes": list(pr_events.EVENTS),
        "expiresAt": expires,
    }


def open_pr() -> dict[str, Any]:
    raw = json.loads(FIXTURE.read_text())[0]["repository"]["p10758"]
    s = pr_board.summarize(raw)
    s.update(queued=False, queue=None, ready=False, blockers=["CI running"])
    return s


class Reader:
    """Answers each read with the summary for each asked PR, which a test can
    change."""

    def __init__(self) -> None:
        self.summary = open_pr()
        self.reads: list[tuple[list[int], float]] = []

    def __call__(self, numbers: list[int], max_age: float) -> list[dict[str, Any]]:
        self.reads.append((numbers, max_age))
        return [{**self.summary, "number": n, "url": f"{URL}{n}"} for n in numbers]


class Clock:
    def __init__(self) -> None:
        self.now = time.time()

    def __call__(self) -> float:
        return self.now


def until(check: Callable[[], bool], step: Callable[[], None]) -> None:
    deadline = time.monotonic() + 10
    while not check():
        assert time.monotonic() < deadline, "timed out"
        step()


def lines(root: Path, name: str) -> list[dict[str, Any]]:
    path = root / "events" / f"{name}.jsonl"
    if not path.exists():
        return []
    return [json.loads(line) for line in path.read_text().splitlines()]


@pytest.fixture
def setup(
    tmp_path: Path, gh: FakeGitHub
) -> Iterator[tuple[Supervisor, Reader, Clock, Path]]:
    root = tmp_path / "cache"
    reader, clock = Reader(), Clock()
    sup = Supervisor(Watcher(root=root, read=reader, clock=clock), clock=clock)
    yield sup, reader, clock, root
    sup.close()


class TestSubscriptions:
    """Tests for the `gh event subscription` commands."""

    def test_find_needs_the_url_and_every_event(self) -> None:
        partial = {**sub(1, "a"), "eventTypes": [pr_events.EVENTS[0]]}
        assert pr_events.find([partial, sub(1, "b")], f"{URL}1") == sub(1, "b")
        assert pr_events.find([partial], f"{URL}1") is None

    def test_a_refused_create_raises(self, gh: FakeGitHub) -> None:
        gh.state({"subs": [], "refuse": "subscription limit reached"})
        with pytest.raises(pr_events.Refused, match="limit"):
            pr_events.create(f"{URL}1")


class TestSupervisor:
    """Tests for the listeners that drive the watcher."""

    def test_it_reuses_a_subscription_and_makes_the_missing_one(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, _, root = setup
        gh.state({"subs": [sub(1, "sub_old")]})
        Fleet("s1", root=root).add_prs([1, 2])
        sup.reconcile()
        assert {n: x.sub for n, x in sup.listeners.items()} == {
            1: "sub_old",
            2: "sub_new1",
        }
        assert len(gh.calls("create")) == 1

    def test_an_event_reads_the_pr_past_the_cache_and_emits_the_change(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, reader, clock, root = setup
        events = {"sub_old": ["com.github.pull_request.merge_conflict.v1"]}
        gh.state({"subs": [sub(1, "sub_old")], "events": events})
        Fleet("s1", root=root).add_prs([1])
        sup.step(0)  # reconcile and the first full poll
        reader.summary = {**open_pr(), "conflicts": True}

        def later() -> None:
            clock.now += pr_watch.GAP
            sup.step(0.2)

        until(lambda: bool(lines(root, "s1")), later)
        [event] = lines(root, "s1")
        assert event["type"] == "conflict"
        assert ([1], 0) in reader.reads

    def test_a_pr_that_leaves_the_fleet_loses_its_listener_and_subscription(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, _, root = setup
        gh.state({"subs": [sub(1, "sub_old")]})
        fleet = Fleet("s1", root=root)
        fleet.add_prs([1])
        sup.reconcile()
        proc = sup.listeners[1].proc
        fleet.remove_prs([1])
        sup.reconcile()
        assert sup.listeners == {}
        assert proc.poll() is not None
        assert gh.subs() == []

    def test_a_subscription_near_its_expiry_is_replaced(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, clock, root = setup
        soon = time.strftime(
            "%Y-%m-%dT%H:%M:%SZ", time.gmtime(clock.now + pr_watch.RENEW / 2)
        )
        gh.state({"subs": [sub(1, "sub_old", soon)]})
        Fleet("s1", root=root).add_prs([1])
        sup.reconcile()
        assert sup.listeners[1].sub == "sub_new1"
        assert [s["id"] for s in gh.subs()] == ["sub_new1"]

    def test_an_exited_listener_is_started_again(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, _, root = setup
        gh.state({"subs": [sub(1, "sub_old")]})
        Fleet("s1", root=root).add_prs([1])
        sup.reconcile()
        old = sup.listeners[1].proc
        old.kill()
        old.wait()
        sup.reconcile()
        assert sup.listeners[1].proc is not old
        assert gh.subs() == [sub(1, "sub_old")]

    def test_a_refusal_reads_the_prs_every_3_minutes_and_says_so_once(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, reader, clock, root = setup
        gh.state({"subs": [], "refuse": "event subscriptions are a preview"})
        Fleet("s1", root=root).add_prs([1, 2, 3])
        sup.step(0)
        assert len(gh.calls("create")) == 2
        clock.now += pr_watch.FALLBACK_POLL
        sup.step(0)
        assert reader.reads[-1] == ([1, 2, 3], 0)
        [note] = lines(root, "s1")
        assert note["type"] == "watch_mode"
        assert "no event subscription for #1, #2, #3" in note["detail"]
        assert "preview" in note["detail"]

    def test_a_refused_pr_waits_twice_as_long_each_time_up_to_an_hour(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, clock, root = setup
        gh.state({"subs": [], "refuse": "limit reached"})
        Fleet("s1", root=root).add_prs([1])
        waits = []
        for _ in range(8):
            sup.reconcile()
            waits.append(sup.failed[1].delay)
            clock.now = sup.failed[1].retry_at
        assert waits == [60, 120, 240, 480, 960, 1920, 3600, 3600]
        assert len(gh.calls("create")) == 8

    def test_subscriptions_are_tried_again_and_the_return_is_noted(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, clock, root = setup
        gh.state({"subs": [], "refuse": "limit reached"})
        Fleet("s1", root=root).add_prs([1])
        sup.reconcile()
        gh.state({"subs": []})
        clock.now += pr_watch.RECONCILE
        sup.reconcile()
        assert 1 in sup.listeners
        assert sup.missing == set()
        assert lines(root, "s1")[-1]["detail"].startswith("events on")

    def test_one_pr_that_cannot_subscribe_skips_only_itself(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, reader, clock, root = setup
        gh.state({"subs": [], "refuse_urls": [f"{URL}1"]})
        Fleet("s1", root=root).add_prs([1, 2, 3])
        sup.step(0)
        assert sorted(sup.listeners) == [2, 3]
        clock.now += pr_watch.FALLBACK_POLL
        sup.step(0)
        assert ([1], 0) in reader.reads
        [note] = lines(root, "s1")
        assert "no event subscription for #1 (no pull request at" in note["detail"]

    def test_a_failed_delete_leaves_the_subscription_to_expire(
        self,
        gh: FakeGitHub,
        setup: tuple[Supervisor, Reader, Clock, Path],
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        sup, _, _, root = setup
        gh.state({"subs": [sub(1, "sub_old")], "fail_delete": True})
        fleet = Fleet("s1", root=root)
        fleet.add_prs([1])
        sup.reconcile()
        fleet.remove_prs([1])
        sup.reconcile()
        assert sup.listeners == {}
        assert "could not delete subscription sub_old" in capsys.readouterr().err

    def test_a_running_listener_is_renewed_before_its_subscription_expires(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, clock, root = setup
        Fleet("s1", root=root).add_prs([1])
        sup.reconcile()
        old = sup.listeners[1]
        clock.now = old.expires - pr_watch.RENEW + 1
        sup.reconcile()
        assert old.proc.poll() is not None
        assert sup.listeners[1].sub == "sub_new2"
        assert [s["id"] for s in gh.subs()] == ["sub_new2"]

    def test_a_merged_pr_loses_its_listener_and_subscription(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, reader, _, root = setup
        gh.state({"subs": [sub(1, "sub_old")]})
        Fleet("s1", root=root).add_prs([1])
        sup.step(0)
        reader.summary = {**open_pr(), "merged": True, "state": "merged"}
        sup.watcher.poll()
        sup.reconcile()
        assert sup.listeners == {}
        assert gh.subs() == []

    def test_a_failed_event_read_is_tried_again(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, reader, clock, root = setup
        Fleet("s1", root=root).add_prs([1])
        sup.step(0)
        reader.summary = {**open_pr(), "conflicts": True, "stale": True}
        sup.pending.add(1)
        clock.now += pr_watch.GAP
        sup.step(0)
        assert sup.retry == {1}
        reader.summary = {**open_pr(), "conflicts": True}
        clock.now += pr_watch.RECONCILE
        sup.step(0)
        assert sup.retry == set()
        assert [e["type"] for e in lines(root, "s1")] == ["conflict"]

    def test_a_burst_of_events_gives_one_read_per_gap(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, reader, clock, root = setup
        Fleet("s1", root=root).add_prs([1])
        sup.step(0)
        sup._read_now({1})
        reader.reads.clear()
        for _ in range(5):
            sup.pending.add(1)
            clock.now += 1
            sup.step(0)
        assert reader.reads == []
        clock.now += pr_watch.GAP
        sup.step(0)
        assert reader.reads.count(([1], 0)) == 1
        assert sup.pending == set()

    def test_a_number_with_no_pr_is_not_read_again(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, _, root = setup
        Fleet("s1", root=root).add_prs([7])

        def gone(numbers: list[int], _: float) -> list[dict[str, Any]]:
            return [pr_board.error_row(n, "no such pull request") for n in numbers]

        sup.watcher.read = gone
        sup._read_now({7})
        assert sup.retry == set()
        assert sup.watcher.poll_logged({7}, 0) is True

    def test_a_pr_that_loses_its_subscription_later_gets_its_own_line(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, _, root = setup
        gh.state({"subs": [], "refuse_urls": [f"{URL}1"]})
        fleet = Fleet("s1", root=root)
        fleet.add_prs([1, 2])
        sup.reconcile()
        gh.state({"subs": gh.subs(), "refuse_urls": [f"{URL}1", f"{URL}3"]})
        fleet.add_prs([3])
        sup.reconcile()
        notes = [e["detail"] for e in lines(root, "s1")]
        assert len(notes) == 2
        assert notes[0].startswith("no event subscription for #1 (")
        assert notes[1].startswith("no event subscription for #3 (")

    def test_a_lost_subscription_is_noted_only_in_the_fleets_of_its_pr(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, clock, root = setup
        gh.state({"subs": [], "refuse_urls": [f"{URL}1"]})
        Fleet("s1", root=root).add_prs([1, 2])
        Fleet("s2", root=root).add_prs([2])
        sup.reconcile()
        assert lines(root, "s2") == []
        [note] = lines(root, "s1")
        assert note["detail"].startswith("no event subscription for #1 (")
        gh.state({"subs": gh.subs()})
        clock.now += pr_watch.RECONCILE
        sup.reconcile()
        assert lines(root, "s2") == []
        assert lines(root, "s1")[-1]["detail"].startswith("events on")

    def test_each_fleet_is_told_when_its_own_prs_have_events_again(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, clock, root = setup
        gh.state({"subs": [], "refuse_urls": [f"{URL}1", f"{URL}2"]})
        Fleet("s1", root=root).add_prs([1])
        Fleet("s2", root=root).add_prs([2])
        sup.reconcile()
        gh.state({"subs": [], "refuse_urls": [f"{URL}2"]})
        clock.now += pr_watch.RECONCILE
        sup.reconcile()
        assert lines(root, "s1")[-1]["detail"].startswith("events on")
        assert len(lines(root, "s2")) == 1
        gh.state({"subs": gh.subs()})
        clock.now += 2 * pr_watch.RECONCILE
        sup.reconcile()
        assert lines(root, "s2")[-1]["detail"].startswith("events on")
        assert len(lines(root, "s1")) == 2
        assert sup.told == set()

    def test_a_failed_full_poll_runs_again_soon(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, clock, root = setup
        Fleet("s1", root=root).add_prs([1])

        def down(numbers: list[int], _: float) -> list[dict[str, Any]]:
            return [pr_board.error_row(n, "could not read: HTTP 502") for n in numbers]

        sup.watcher.read = down
        sup.step(0)
        assert sup.next_poll == clock.now + pr_watch.RECONCILE

    def test_a_full_poll_with_one_bad_number_still_counts(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, reader, clock, root = setup
        Fleet("s1", root=root).add_prs([1, 2])

        def partial(numbers: list[int], age: float) -> list[dict[str, Any]]:
            good = reader([n for n in numbers if n != 2], age)
            return [*good, pr_board.error_row(2, "no such pull request")]

        sup.watcher.read = partial
        sup.step(0)
        assert sup.next_poll == clock.now + pr_watch.FULL_POLL

    def test_two_bad_numbers_do_not_keep_later_prs_from_subscribing(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, clock, root = setup
        bad = [f"{URL}1", f"{URL}2"]
        gh.state({"subs": [], "refuse_urls": bad})
        Fleet("s1", root=root).add_prs([1, 2, 3])
        sup.reconcile()
        assert sup.listeners == {}
        assert sup.failed[3].delay == pr_watch.RECONCILE
        clock.now += pr_watch.RECONCILE
        sup.reconcile()
        assert sorted(sup.listeners) == [3]
        assert sup.failed[1].delay == 2 * pr_watch.RECONCILE

    def test_a_pr_on_its_way_to_the_queue_is_read_every_3_minutes(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, reader, clock, root = setup
        Fleet("s1", root=root).add_prs([1, 2])
        reader.summary = {**open_pr(), "queued": True}
        sup.step(0)
        reader.reads.clear()
        clock.now += pr_watch.FALLBACK_POLL
        sup.step(0)
        assert ([1, 2], 0) in reader.reads

    def test_a_second_supervisor_exits(
        self,
        gh: FakeGitHub,
        setup: tuple[Supervisor, Reader, Clock, Path],
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        import fcntl

        sup, reader, _, root = setup
        Fleet("s1", root=root).add_prs([1])
        with (root / "supervisor.lock").open("w") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            sup.run()
        assert reader.reads == []
        assert "another watcher runs" in capsys.readouterr().err

    def test_with_events_the_full_poll_runs_every_15_minutes(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, clock, root = setup
        Fleet("s1", root=root).add_prs([1])
        sup.step(0)
        assert sup.next_poll == clock.now + pr_watch.FULL_POLL

    def test_close_keeps_the_subscriptions(
        self, gh: FakeGitHub, setup: tuple[Supervisor, Reader, Clock, Path]
    ) -> None:
        sup, _, _, root = setup
        gh.state({"subs": [sub(1, "sub_old")]})
        Fleet("s1", root=root).add_prs([1])
        sup.reconcile()
        sup.close()
        assert sup.listeners == {}
        assert gh.subs() == [sub(1, "sub_old")]
