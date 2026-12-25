#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import copy
import json
import plistlib
import subprocess
from pathlib import Path
from typing import Any

import pytest

from agent import pr_board, pr_watch
from agent.fleet import Fleet
from agent.pr_board import Transient
from agent.pr_watch import Watcher

FIXTURE = Path(__file__).parent / "fixtures" / "pr_board" / "fetch.json"


def summary(n: int) -> dict[str, Any]:
    """The summary of a PR from the first page of the recorded fetch."""
    raw = json.loads(FIXTURE.read_text())[0]["repository"][f"p{n}"]
    return pr_board.summarize(raw)


def open_pr() -> dict[str, Any]:
    """PR 10758 out of the queue, open and not ready."""
    s = summary(10758)
    s.update(queued=False, queue=None, ready=False, blockers=["CI running"])
    return s


class TestEvents:
    """Tests for the changes between two summaries of one PR."""

    def test_no_change_gives_no_event(self) -> None:
        assert pr_watch.events(open_pr(), open_pr()) == []

    def test_a_merge_is_the_only_event(self) -> None:
        new = {**open_pr(), "merged": True, "state": "merged", "conflicts": True}
        assert pr_watch.events(open_pr(), new) == [("merged", "merged")]

    def test_a_close(self) -> None:
        new = {**open_pr(), "state": "closed"}
        assert pr_watch.events(open_pr(), new)[0][0] == "closed"

    def test_a_dequeue(self) -> None:
        assert pr_watch.events(summary(10758), open_pr())[0][0] == "dequeued"

    def test_a_new_conflict(self) -> None:
        new = {**open_pr(), "conflicts": True}
        assert pr_watch.events(open_pr(), new) == [("conflict", "conflicts with main")]

    def test_a_ci_failure_names_the_failed_checks(self) -> None:
        new = copy.deepcopy(open_pr())
        new["checks"].update(ci="fail", failed=["Core", "OK"])
        assert pr_watch.events(open_pr(), new) == [("ci_failed", "CI failed: Core, OK")]

    def test_a_new_score_of_the_head(self) -> None:
        old = copy.deepcopy(open_pr())
        old["sedosaur"].update(score=None, sha=None)
        [(kind, detail)] = pr_watch.events(old, open_pr())
        assert kind == "score"
        assert detail == "Sedosaur 5/5 on 6623a96"

    def test_a_review_that_has_not_scored_the_head_gives_no_event(self) -> None:
        running = copy.deepcopy(open_pr())
        running["sedosaur"].update(score=None, conclusion="in_progress")
        assert pr_watch.events(open_pr(), running) == []
        assert pr_watch.events(running, open_pr())[0][0] == "score"

    def test_a_reopen(self) -> None:
        closed = {**open_pr(), "state": "closed"}
        assert pr_watch.events(closed, open_pr()) == [("reopened", "reopened")]

    def test_a_push_that_makes_the_score_old_gives_no_event(self) -> None:
        new = copy.deepcopy(open_pr())
        new["sedosaur"]["on_head"] = False
        assert pr_watch.events(open_pr(), new) == []

    def test_new_reviews_and_threads(self) -> None:
        new = {
            **open_pr(),
            "approvals": ["ann"],
            "changes_requested": ["bob"],
            "threads": 2,
        }
        assert pr_watch.events(open_pr(), new) == [
            ("review", "ann approved"),
            ("review", "bob requested changes"),
            ("threads", "2 open review threads"),
        ]

    def test_a_pull_request_that_became_ready(self) -> None:
        new = {**open_pr(), "ready": True, "blockers": []}
        assert pr_watch.events(open_pr(), new) == [
            ("ready", "ready: needs a human review")
        ]
        bot = {**new, "tier": "review/bot"}
        assert pr_watch.events(open_pr(), bot)[0][1] == "ready: the bot queues it"


class Reader:
    """Serves one list of summaries per poll and records what was asked."""

    def __init__(self, *polls: list[dict[str, Any]]) -> None:
        self.polls = list(polls)
        self.asked: list[list[int]] = []
        self.ages: list[float] = []

    def __call__(self, numbers: list[int], max_age: float) -> list[dict[str, Any]]:
        self.asked.append(numbers)
        self.ages.append(max_age)
        return self.polls.pop(0) if self.polls else []


def lines(root: Path, name: str) -> list[dict[str, Any]]:
    path = root / "events" / f"{name}.jsonl"
    if not path.exists():
        return []
    return [json.loads(line) for line in path.read_text().splitlines()]


class TestWatcher:
    """Tests for polling every fleet and appending its events."""

    def test_the_first_sight_of_a_pr_gives_no_event(self, tmp_path: Path) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758])
        w = Watcher(root=tmp_path, read=Reader([open_pr()]), clock=lambda: 0)
        assert w.poll() == 0
        assert lines(tmp_path, "s1") == []

    def test_a_change_goes_to_each_fleet_that_watches_the_pr(
        self, tmp_path: Path
    ) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758])
        Fleet("s2", root=tmp_path).add_prs([10758, 4335])
        conflicting = {**open_pr(), "conflicts": True}
        reader = Reader([open_pr(), summary(4335)], [conflicting, summary(4335)])
        w = Watcher(root=tmp_path, read=reader, clock=lambda: 0)
        w.poll()
        assert w.poll() == 2
        assert reader.asked == [[4335, 10758], [4335, 10758]]
        [event] = lines(tmp_path, "s1")
        assert event == {
            "time": "1970-01-01T00:00:00Z",
            "pr": 10758,
            "url": "https://github.com/synnaxlabs/synnax/pull/10758",
            "type": "conflict",
            "detail": "conflicts with main",
            "ready": False,
            "blockers": ["CI running"],
        }
        assert [e["pr"] for e in lines(tmp_path, "s2")] == [10758]

    def test_a_merged_pr_is_not_read_again(self, tmp_path: Path) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758])
        merged = {**open_pr(), "merged": True, "state": "merged"}
        reader = Reader([open_pr()], [merged])
        w = Watcher(root=tmp_path, read=reader)
        w.poll()
        w.poll()
        assert w.poll() == 0
        assert len(reader.asked) == 2
        assert [e["type"] for e in lines(tmp_path, "s1")] == ["merged"]

    def test_a_closed_pr_is_read_only_by_the_full_poll_which_sees_a_reopen(
        self, tmp_path: Path
    ) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758])
        closed = {**open_pr(), "state": "closed"}
        reader = Reader([open_pr()], [closed], [open_pr()])
        w = Watcher(root=tmp_path, read=reader)
        w.poll()
        w.poll()
        assert w.live() == set()
        assert w.poll({10758}, 0) == 0
        assert w.poll() == 1
        assert [e["type"] for e in lines(tmp_path, "s1")] == ["closed", "reopened"]
        assert w.live() == {10758}

    def test_a_pr_that_leaves_and_comes_back_is_seen_the_first_time_again(
        self, tmp_path: Path
    ) -> None:
        fleet = Fleet("s1", root=tmp_path)
        fleet.add_prs([10758, 4335])
        conflicting = {**open_pr(), "conflicts": True}
        reader = Reader([open_pr(), summary(4335)], [summary(4335)], [conflicting])
        w = Watcher(root=tmp_path, read=reader)
        w.poll()
        fleet.remove_prs([10758])
        w.poll()
        saved = json.loads((tmp_path / "watch" / "s1.json").read_text())
        assert list(saved["prs"]) == ["4335"]
        fleet.remove_prs([4335])
        fleet.add_prs([10758])
        assert w.poll() == 0
        assert lines(tmp_path, "s1") == []

    def test_a_state_saved_by_another_version_gives_no_event(
        self, tmp_path: Path
    ) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758])
        state = tmp_path / "watch" / "s1.json"
        state.parent.mkdir(parents=True)
        state.write_text(json.dumps({"10758": {"state": "open"}}))
        conflicting = {**open_pr(), "conflicts": True}
        w = Watcher(root=tmp_path, read=Reader([conflicting]))
        assert w.queued() == set()
        assert w.poll() == 0
        assert lines(tmp_path, "s1") == []
        saved = json.loads(state.read_text())
        assert saved == {"version": pr_board.VERSION, "prs": {"10758": conflicting}}

    def test_a_pr_without_a_fresh_summary_is_unread(self, tmp_path: Path) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758, 4335])
        stale = {**open_pr(), "stale": True}
        w = Watcher(root=tmp_path, read=Reader([stale, summary(4335)]))
        w.poll({10758, 4335}, 0)
        assert w.unread == {10758}

    def test_queued_lists_the_prs_the_queue_can_drop(self, tmp_path: Path) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758, 4335])
        queued = {**open_pr(), "queued": True}
        w = Watcher(root=tmp_path, read=Reader([queued, summary(4335)]))
        w.poll()
        assert w.queued() == {10758}

    def test_a_stale_summary_gives_no_event(self, tmp_path: Path) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758])
        stale = {**open_pr(), "conflicts": True, "stale": True}
        w = Watcher(root=tmp_path, read=Reader([open_pr()], [stale]))
        w.poll()
        assert w.poll() == 0

    def test_an_error_row_gives_no_event_and_keeps_the_last_summary(
        self, tmp_path: Path
    ) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758])
        error = pr_board.error_row(10758, "could not read: HTTP 502")
        conflicting = {**open_pr(), "conflicts": True}
        reader = Reader([open_pr()], [error], [conflicting])
        w = Watcher(root=tmp_path, read=reader)
        w.poll()
        assert w.poll() == 0
        assert w.poll() == 1
        assert [e["type"] for e in lines(tmp_path, "s1")] == ["conflict"]

    def test_no_fleet_needs_no_read(self, tmp_path: Path) -> None:
        reader = Reader()
        assert Watcher(root=tmp_path, read=reader).poll() == 0
        assert reader.asked == []

    def test_a_failed_poll_is_logged_and_returns_false(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        Fleet("s1", root=tmp_path).add_prs([1])

        def down(_: list[int], __: float) -> list[dict[str, Any]]:
            raise Transient("HTTP 502")

        assert Watcher(root=tmp_path, read=down).poll_logged() is False
        assert "poll failed: HTTP 502" in capsys.readouterr().err

    def test_a_poll_that_reads_no_pr_logs_why(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758])
        error = pr_board.error_row(10758, "could not read: connection reset by peer")
        w = Watcher(root=tmp_path, read=Reader([error]))
        assert w.poll_logged() is False
        err = capsys.readouterr().err
        assert "poll failed: no PR was read: could not read: connection reset" in err

    def test_a_failed_cache_write_is_logged_and_the_poll_passes(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758])
        page = json.loads(FIXTURE.read_text())[0]["repository"]["p10758"]
        page["mergeable"] = "MERGEABLE"
        for c in pr_board.CONNECTIONS:
            conn = pr_board._get(page, c.path)
            if conn:
                conn["pageInfo"]["hasNextPage"] = False

        def full(_: Any, __: dict[str, Any]) -> None:
            raise OSError(28, "No space left on device")

        monkeypatch.setattr(pr_board.Cache, "put", full)
        w = Watcher(root=tmp_path, sleep=lambda _: None)
        monkeypatch.setattr(
            pr_watch, "gh_query", lambda _: {"repository": {"p10758": page}}
        )
        assert w.poll_logged() is True
        assert "could not cache #10758: [Errno 28]" in capsys.readouterr().err

    @pytest.mark.parametrize("method", ["_save", "_append"])
    def test_a_failed_write_of_the_watcher_is_logged_as_a_failed_poll(
        self,
        method: str,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        Fleet("s1", root=tmp_path).add_prs([10758])
        conflicting = {**open_pr(), "conflicts": True}
        w = Watcher(root=tmp_path, read=Reader([open_pr()], [conflicting]))
        assert w.poll_logged() is True

        def full(*_: Any) -> None:
            raise OSError(28, "No space left on device")

        monkeypatch.setattr(Watcher, method, full)
        assert w.poll_logged() is False
        assert "poll failed: [Errno 28] No space left" in capsys.readouterr().err

    def test_a_second_watcher_skips_the_poll(self, tmp_path: Path) -> None:
        import fcntl

        Fleet("s1", root=tmp_path).add_prs([1])
        with (tmp_path / "watch.lock").open("w") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            reader = Reader()
            assert Watcher(root=tmp_path, read=reader).poll_logged() is False
            assert reader.asked == []


class TestPlist:
    """Tests for the launchd agent."""

    def test_launchd_keeps_the_supervisor_running(self, tmp_path: Path) -> None:
        text = pr_watch.plist(
            python="/usr/bin/python3",
            script=Path("/repo/scripts/agent/pr_watch.py"),
            path="/opt/homebrew/bin:/usr/bin",
            root=tmp_path,
        )
        agent = plistlib.loads(text.encode())
        assert agent["Label"] == "com.synnaxlabs.pr-watch"
        assert agent["ProgramArguments"] == [
            "/usr/bin/python3",
            "/repo/scripts/agent/pr_watch.py",
        ]
        assert agent["KeepAlive"] is True
        assert agent["ProcessType"] == "Standard"
        assert agent["EnvironmentVariables"]["SYNNAX_AGENT_CACHE"] == str(tmp_path)
        assert agent["StandardErrorPath"] == str(tmp_path / "watch.log")

    def test_install_dry_run_prints_the_agent(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        monkeypatch.setenv("SYNNAX_AGENT_CACHE", str(tmp_path))
        assert pr_watch.main(["install", "--dry-run"]) == 0
        agent = plistlib.loads(capsys.readouterr().out.encode())
        assert agent["ProgramArguments"][-1].endswith("pr_watch.py")

    def test_once_polls_one_time(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setenv("SYNNAX_AGENT_CACHE", str(tmp_path))
        assert pr_watch.main(["--once"]) == 0

    def test_install_writes_the_agent_and_loads_it(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setenv("HOME", str(tmp_path))
        monkeypatch.setenv("SYNNAX_AGENT_CACHE", str(tmp_path / "cache"))
        calls: list[list[str]] = []

        def run(cmd: list[str], **_: Any) -> None:
            calls.append(cmd)

        monkeypatch.setattr(subprocess, "run", run)
        assert pr_watch.main(["install"]) == 0
        target = tmp_path / "Library" / "LaunchAgents" / "com.synnaxlabs.pr-watch.plist"
        assert plistlib.loads(target.read_bytes())["KeepAlive"] is True
        assert calls[0][:2] == ["launchctl", "bootout"]
        assert calls[1][:2] == ["launchctl", "bootstrap"]
        assert calls[1][-1] == str(target)


class TestRead:
    """Tests for the default read of the watcher."""

    def test_it_reads_the_shared_cache(self, tmp_path: Path) -> None:
        pr_board.Cache(tmp_path).put(open_pr())
        [s] = Watcher(root=tmp_path).read([10758], pr_board.MAX_AGE)
        assert s["number"] == 10758
