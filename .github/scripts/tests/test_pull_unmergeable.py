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
import subprocess
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH

import pull_unmergeable
from pull_unmergeable import CommentFailed, choose, failed_jobs, reason, sweep

REPO = "synnaxlabs/synnax"
NOW = datetime(2026, 12, 7, 7, 0, tzinfo=UTC)
OLD = "2026-12-07T06:30:00Z"
RECENT = "2026-12-07T06:55:00Z"


def entry(
    position: int, state: str, *, mergeable: str = "MERGEABLE", base: str = "main"
) -> dict[str, Any]:
    return {
        "position": position,
        "state": state,
        "enqueuedAt": "2026-12-07T06:00:00Z",
        "pullRequest": {
            "id": f"PR_{position}",
            "number": 10000 + position,
            "mergeable": mergeable,
            "baseRefName": base,
        },
        "headCommit": {"oid": f"sha{position}"},
    }


def gate(e: dict[str, Any], name: str, state: str) -> dict[str, Any]:
    """Returns e with one required gate of its merge group in state."""
    commit = dict(e["headCommit"])
    if name == "Review gate":
        commit["status"] = {"context": {"state": state}}
    else:
        runs = {"nodes": [{"conclusion": state}]}
        other: dict[str, Any] = {"checkRuns": {"nodes": []}}
        commit["checkSuites"] = {"nodes": [other, {"checkRuns": runs}]}
    return {**e, "headCommit": commit}


def run(
    *,
    status: str = "completed",
    conclusion: str = "failure",
    attempt: int = 2,
    updated_at: str = OLD,
) -> dict[str, Any]:
    return {
        "id": 43090120253,
        "html_url": "https://github.com/synnaxlabs/synnax/actions/runs/43090120253",
        "status": status,
        "conclusion": conclusion,
        "run_attempt": attempt,
        "updated_at": updated_at,
    }


class TestChoose:
    """Tests the choice of the entry to remove."""

    def test_should_pick_nothing_when_every_entry_can_merge(self) -> None:
        entries = [entry(1, "AWAITING_CHECKS"), entry(2, "MERGEABLE")]
        assert choose(entries, lambda _: run(), NOW) is None

    def test_should_pick_a_conflicting_entry_without_a_run(self) -> None:
        conflict = entry(2, "UNMERGEABLE", mergeable="CONFLICTING")
        assert choose([entry(1, "MERGEABLE"), conflict], lambda _: None, NOW) == (
            conflict,
            None,
        )

    def test_should_pick_an_entry_with_no_merge_group(self) -> None:
        orphan = {**entry(1, "UNMERGEABLE"), "headCommit": None}
        assert choose([orphan], lambda _: None, NOW) == (orphan, None)

    def test_should_leave_a_stacked_entry_and_the_entries_behind_it(self) -> None:
        child = {**entry(2, "UNMERGEABLE", base="parent"), "headCommit": None}
        entries = [entry(1, "MERGEABLE"), child, entry(3, "UNMERGEABLE")]
        assert choose(entries, lambda _: run(), NOW) is None

    def test_should_pick_the_lowest_position_first(self) -> None:
        first, second = entry(3, "UNMERGEABLE"), entry(5, "UNMERGEABLE")
        chosen = choose([second, first], lambda _: run(), NOW)
        assert chosen is not None
        assert chosen[0] is first

    def test_should_wait_while_the_run_is_in_progress(self) -> None:
        behind = entry(5, "UNMERGEABLE")
        runs = {"sha3": run(status="in_progress"), "sha5": run()}
        assert choose([entry(3, "UNMERGEABLE"), behind], runs.get, NOW) is None

    def test_should_wait_for_a_rerun_of_a_recent_first_attempt(self) -> None:
        recent = run(attempt=1, updated_at=RECENT)
        assert choose([entry(1, "UNMERGEABLE")], lambda _: recent, NOW) is None

    def test_should_pick_a_first_attempt_that_was_not_rerun(self) -> None:
        stale = run(attempt=1, updated_at=OLD)
        assert choose([entry(1, "UNMERGEABLE")], lambda _: stale, NOW) is not None

    def test_should_pick_an_entry_whose_run_passed_long_ago(self) -> None:
        passed = run(conclusion="success", attempt=1, updated_at=OLD)
        assert choose([entry(1, "UNMERGEABLE")], lambda _: passed, NOW) is not None

    def test_should_wait_after_a_rerun_that_just_passed(self) -> None:
        passed = run(conclusion="success", attempt=2, updated_at=RECENT)
        assert choose([entry(1, "UNMERGEABLE")], lambda _: passed, NOW) is None

    def test_should_pick_a_recent_failed_rerun(self) -> None:
        failed = run(attempt=2, updated_at=RECENT)
        assert choose([entry(1, "UNMERGEABLE")], lambda _: failed, NOW) is not None

    @pytest.mark.parametrize(
        ("name", "state"), [("Review gate", "FAILURE"), ("CodeQL gate", "FAILURE")]
    )
    def test_should_pick_a_failed_gate_while_ci_runs(
        self, name: str, state: str
    ) -> None:
        held = gate(entry(1, "UNMERGEABLE"), name, state)
        running = run(status="in_progress")
        assert choose([held], lambda _: running, NOW) == (held, None)

    def test_should_wait_for_a_review_gate_without_a_status(self) -> None:
        held = {**entry(1, "UNMERGEABLE")}
        held["headCommit"] = {"oid": "sha1", "status": None, "checkSuites": None}
        assert choose([held], lambda _: run(status="in_progress"), NOW) is None

    def test_should_wait_for_a_gate_that_passed(self) -> None:
        held = gate(entry(1, "UNMERGEABLE"), "Review gate", "SUCCESS")
        running = run(status="in_progress")
        assert choose([held], lambda _: running, NOW) is None

    def test_should_wait_for_an_entry_without_a_run(self) -> None:
        assert choose([entry(1, "UNMERGEABLE")], lambda _: None, NOW) is None


class TestReason:
    """Tests the reason the comment gives."""

    def test_should_name_a_conflict(self) -> None:
        assert "conflicts" in reason(entry(1, "UNMERGEABLE"), None, [])

    def test_should_name_a_failed_gate(self) -> None:
        held = gate(entry(1, "UNMERGEABLE"), "CodeQL gate", "FAILURE")
        assert "`CodeQL gate` failed" in reason(held, None, [])

    def test_should_name_the_failed_jobs_and_the_conclusion(self) -> None:
        text = reason(entry(1, "UNMERGEABLE"), run(), ["Console / Test (1/3)"])
        assert "`Console / Test (1/3)`" in text
        assert "attempt 2" in text
        assert "`failure`" in text

    def test_should_give_the_real_conclusion_without_failed_jobs(self) -> None:
        text = reason(entry(1, "UNMERGEABLE"), run(conclusion="startup_failure"), [])
        assert "`startup_failure`" in text
        assert "no job ended as failed" in text

    def test_should_name_another_check_when_ci_passed(self) -> None:
        text = reason(entry(1, "UNMERGEABLE"), run(conclusion="success"), [])
        assert "another required check" in text


def job(name: str, conclusion: str, at: str, runner: int | None = 7) -> dict[str, Any]:
    return {
        "name": name,
        "conclusion": conclusion,
        "runner_id": runner,
        "completed_at": at,
    }


JOBS = [
    job("Console / Test (ubuntu-latest, 2/3)", "failure", "2026-12-07T06:20:00Z"),
    job("Core / Test (ubuntu-latest)", "cancelled", "2026-12-07T06:21:31Z"),
    job("Fail fast", "failure", "2026-12-07T06:21:30Z"),
    job("OK", "failure", "2026-12-07T06:21:35Z"),
]


class TestFailedJobs:
    """Tests the jobs that the comment names."""

    def test_should_name_a_failed_job_but_not_one_fail_fast_cancelled(self) -> None:
        assert failed_jobs(JOBS) == ["Console / Test (ubuntu-latest, 2/3)"]

    def test_should_name_a_job_that_timed_out_as_cancelled(self) -> None:
        timeout = job("Integration / driver", "cancelled", "2026-12-07T06:19:00Z")
        assert "Integration / driver" in failed_jobs([*JOBS, timeout])

    def test_should_ignore_a_cancelled_job_without_a_runner(self) -> None:
        queued = job("Driver / Test", "cancelled", "2026-12-07T06:19:00Z", None)
        assert "Driver / Test" not in failed_jobs([*JOBS, queued])


class FakeAPI:
    """Answers the `gh api` calls of a sweep and records the writes."""

    def __init__(self, entries: list[dict[str, Any]], runs: dict[str, Any]) -> None:
        self.entries = entries
        self.runs = runs
        self.writes: list[tuple[str, ...]] = []
        self.queued = False
        self.refuse: set[str] = set()
        self.comments: list[str] = []

    def read(self, *args: str) -> str:
        path = args[0]
        if path == "graphql" and "mergeQueueEntry" in args[2]:
            pull = {"mergeQueueEntry": {"position": 1} if self.queued else None}
            return json.dumps({"data": {"repository": {"pullRequest": pull}}})
        if path == "graphql":
            nodes = {"nodes": self.entries}
            queue = {"mergeQueue": {"entries": nodes}}
            return json.dumps({"data": {"repository": queue}})
        if "/workflows/ci.yaml/runs" in path:
            sha = path.split("head_sha=")[1].split("&")[0]
            return json.dumps(self.runs.get(sha))
        if path.endswith("/comments"):
            mark = args[-1].split('startswith("')[1].split('")')[0]
            return "".join("1\n" for c in self.comments if c.startswith(mark))
        if path.endswith("/jobs?filter=latest&per_page=100"):
            return "".join(json.dumps(j) + "\n" for j in JOBS)
        raise AssertionError(f"unexpected read: {args}")

    def write(self, *args: str) -> str:
        self.writes.append(args)
        kind = "dequeue" if args[0] == "graphql" else "comment"
        if kind in self.refuse:
            raise subprocess.CalledProcessError(1, "gh")
        if kind == "comment":
            self.comments.append(args[-1].removeprefix("body="))
        return ""


class TestSweep:
    """Tests the removal and the comment."""

    def test_should_remove_and_comment_with_the_failed_job(self) -> None:
        api = FakeAPI([entry(1, "MERGEABLE"), entry(4, "UNMERGEABLE")], {"sha4": run()})
        line = sweep(api.read, api.write, REPO, NOW)
        assert line is not None
        assert line.startswith("Removed #10004")
        dequeue, comment = api.writes
        assert "dequeuePullRequest" in dequeue[2]
        assert dequeue[-1] == "id=PR_4"
        assert comment[0] == f"repos/{REPO}/issues/10004/comments"
        assert "`Console / Test (ubuntu-latest, 2/3)`" in comment[-1]
        assert "Fail fast" not in comment[-1]
        assert "Core / Test" not in comment[-1]

    def test_should_comment_after_a_failed_dequeue_that_landed(self) -> None:
        api = FakeAPI([entry(4, "UNMERGEABLE")], {"sha4": run()})
        api.refuse = {"dequeue"}
        assert sweep(api.read, api.write, REPO, NOW) is not None
        assert len(api.writes) == 2

    def test_should_raise_after_a_failed_dequeue_that_did_not_land(self) -> None:
        api = FakeAPI([entry(4, "UNMERGEABLE")], {"sha4": run()})
        api.refuse = {"dequeue"}
        api.queued = True
        with pytest.raises(subprocess.CalledProcessError):
            sweep(api.read, api.write, REPO, NOW)
        assert len(api.writes) == 1

    def test_should_keep_the_line_when_the_comment_fails(self) -> None:
        api = FakeAPI([entry(4, "UNMERGEABLE")], {"sha4": run()})
        api.refuse = {"comment"}
        with pytest.raises(CommentFailed) as e:
            sweep(api.read, api.write, REPO, NOW)
        assert e.value.args[0].startswith("Removed #10004")

    def test_should_comment_once_on_a_stacked_entry_that_holds_the_queue(self) -> None:
        child = entry(2, "UNMERGEABLE", base="parent")
        api = FakeAPI([entry(1, "MERGEABLE"), child, entry(3, "UNMERGEABLE")], {})
        line = sweep(api.read, api.write, REPO, NOW)
        assert line is not None
        assert line.startswith("#10002 holds the merge queue at position 2.")
        assert "`parent`" in line
        (comment,) = api.writes
        assert comment[0] == f"repos/{REPO}/issues/10002/comments"
        assert comment[-1].startswith(
            "body=<!-- queue:stacked 2026-12-07T06:00:00Z -->"
        )

    def test_should_stay_quiet_on_a_stacked_entry_it_already_flagged(self) -> None:
        api = FakeAPI([entry(2, "UNMERGEABLE", base="parent")], {})
        assert sweep(api.read, api.write, REPO, NOW) is not None
        assert sweep(api.read, api.write, REPO, NOW) is None
        assert len(api.writes) == 1

    def test_should_flag_a_stacked_entry_again_after_it_reenters_the_queue(
        self,
    ) -> None:
        child = entry(2, "UNMERGEABLE", base="parent")
        api = FakeAPI([child], {})
        assert sweep(api.read, api.write, REPO, NOW) is not None
        api.entries = [{**child, "enqueuedAt": "2026-12-07T06:40:00Z"}]
        line = sweep(api.read, api.write, REPO, NOW)
        assert line is not None
        assert line.startswith("#10002 holds the merge queue")
        assert len(api.writes) == 2
        assert api.comments[-1].startswith(
            "<!-- queue:stacked 2026-12-07T06:40:00Z -->"
        )

    def test_should_keep_the_stack_line_when_its_comment_fails(self) -> None:
        api = FakeAPI([entry(2, "UNMERGEABLE", base="parent")], {})
        api.refuse = {"comment"}
        with pytest.raises(CommentFailed) as e:
            sweep(api.read, api.write, REPO, NOW)
        assert e.value.args[0].startswith("#10002 holds the merge queue")

    def test_should_ignore_a_stacked_entry_behind_another_unmergeable_one(
        self,
    ) -> None:
        api = FakeAPI(
            [entry(1, "UNMERGEABLE"), entry(2, "UNMERGEABLE", base="parent")],
            {"sha1": run()},
        )
        line = sweep(api.read, api.write, REPO, NOW)
        assert line is not None
        assert line.startswith("Removed #10001")

    def test_should_write_nothing_when_no_entry_is_chosen(self) -> None:
        api = FakeAPI([entry(1, "AWAITING_CHECKS")], {})
        assert sweep(api.read, api.write, REPO, NOW) is None
        assert api.writes == []


class TestMain:
    """Tests the entry point, which reads with retries and writes once."""

    def test_should_print_the_removal(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        api = FakeAPI([entry(1, "UNMERGEABLE", mergeable="CONFLICTING")], {})
        retries: list[bool] = []

        def gh(*args: str, retry: bool) -> str:
            retries.append(retry)
            return api.read(*args) if retry else api.write(*args)

        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setattr(pull_unmergeable, "_gh", gh)
        pull_unmergeable.main()
        assert capsys.readouterr().out.startswith("Removed #10001")
        assert retries == [True, False, False]

    def test_should_print_the_line_and_fail_when_the_comment_fails(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        api = FakeAPI([entry(1, "UNMERGEABLE", mergeable="CONFLICTING")], {})
        api.refuse = {"comment"}
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setattr(
            pull_unmergeable,
            "_gh",
            lambda *a, retry: api.read(*a) if retry else api.write(*a),
        )
        with pytest.raises(SystemExit):
            pull_unmergeable.main()
        assert capsys.readouterr().out.startswith("Removed #10001")

    def test_should_print_nothing_without_a_removal(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        api = FakeAPI([], {})
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setattr(pull_unmergeable, "_gh", lambda *a, retry: api.read(*a))
        pull_unmergeable.main()
        assert capsys.readouterr().out == ""


def test_gh_should_call_gh_api_without_retries(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    gh = FakeGH(tmp_path)
    gh.serve("api graphql", {"ok": True})
    monkeypatch.setenv("PATH", f"{gh.bin_dir}:{os.environ['PATH']}")
    assert json.loads(pull_unmergeable._gh("graphql", retry=False)) == {"ok": True}
    assert gh.calls() == [["api", "graphql"]]
