#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import subprocess
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest
import yaml
from scripts_common import FakeGH, stub_env, write_stubs

import pull_unmergeable
from pull_unmergeable import (
    QUERY,
    CommentFailed,
    Line,
    choose,
    failed_gates,
    failed_jobs,
    infra_only,
    reason,
    sweep,
)
from stable_checks import Check

REPO = "synnaxlabs/synnax"
NOW = datetime(2026, 12, 7, 7, 0, tzinfo=UTC)
OLD = "2026-12-07T06:30:00Z"
RECENT = "2026-12-07T06:55:00Z"


def entry(
    position: int,
    state: str,
    *,
    mergeable: str = "MERGEABLE",
    base: str = "main",
    head: str = "",
    enqueued: str = OLD,
) -> dict[str, Any]:
    return {
        "position": position,
        "state": state,
        "enqueuedAt": enqueued,
        "pullRequest": {
            "id": f"PR_{position}",
            "number": 10000 + position,
            "mergeable": mergeable,
            "baseRefName": base,
            "headRefName": head or f"head{position}",
        },
        "headCommit": {"oid": f"sha{position}"},
    }


def gate(name: str, state: str) -> dict[str, Any]:
    """Returns a merge group commit, as GATES reads it, with one required gate in
    state."""
    if name == "Review gate":
        return {"status": {"context": {"state": state}}, "checkSuites": {"nodes": []}}
    runs = {"nodes": [{"conclusion": state}]}
    other: dict[str, Any] = {"checkRuns": {"nodes": []}}
    return {"status": None, "checkSuites": {"nodes": [other, {"checkRuns": runs}]}}


def no_gates(_: str) -> list[str]:
    return []


def no_jobs(_: int) -> list[dict[str, Any]]:
    return []


RUN_URL = "https://github.com/synnaxlabs/synnax/actions/runs/"


def run(
    *,
    status: str = "completed",
    conclusion: str = "failure",
    attempt: int = 2,
    updated_at: str = OLD,
    started: str = OLD,
    id: int = 43090120253,
) -> dict[str, Any]:
    return {
        "id": id,
        "html_url": f"{RUN_URL}{id}",
        "status": status,
        "conclusion": conclusion,
        "run_attempt": attempt,
        "updated_at": updated_at,
        "run_started_at": started,
    }


class TestChoose:
    """Tests the choice of the entry to remove."""

    def test_should_pick_nothing_when_every_entry_can_merge(self) -> None:
        entries = [entry(1, "AWAITING_CHECKS"), entry(2, "MERGEABLE")]
        assert choose(entries, lambda _: run(), no_gates, no_jobs, NOW) is None

    def test_should_pick_a_conflicting_entry_without_a_run(self) -> None:
        conflict = entry(2, "UNMERGEABLE", mergeable="CONFLICTING")
        assert choose(
            [entry(1, "MERGEABLE"), conflict], lambda _: None, no_gates, no_jobs, NOW
        ) == (
            conflict,
            None,
        )

    def test_should_pick_an_entry_with_no_merge_group(self) -> None:
        orphan = {**entry(1, "UNMERGEABLE"), "headCommit": None}
        assert choose([orphan], lambda _: None, no_gates, no_jobs, NOW) == (
            orphan,
            None,
        )

    def test_should_leave_a_stacked_entry_and_the_entries_behind_it(self) -> None:
        child = {**entry(2, "UNMERGEABLE", base="parent"), "headCommit": None}
        entries = [entry(1, "MERGEABLE"), child, entry(3, "UNMERGEABLE")]
        assert choose(entries, lambda _: run(), no_gates, no_jobs, NOW) is None

    def test_should_pick_the_lowest_position_first(self) -> None:
        first, second = entry(3, "UNMERGEABLE"), entry(5, "UNMERGEABLE")
        chosen = choose([second, first], lambda _: run(), no_gates, no_jobs, NOW)
        assert chosen is not None
        assert chosen[0] is first

    def test_should_wait_while_the_run_is_in_progress(self) -> None:
        behind = entry(5, "UNMERGEABLE")
        runs = {"sha3": run(status="in_progress"), "sha5": run()}
        assert (
            choose([entry(3, "UNMERGEABLE"), behind], runs.get, no_gates, no_jobs, NOW)
            is None
        )

    def test_should_wait_for_a_rerun_of_a_recent_first_attempt(self) -> None:
        recent = run(attempt=1, updated_at=RECENT)
        assert (
            choose([entry(1, "UNMERGEABLE")], lambda _: recent, no_gates, no_jobs, NOW)
            is None
        )

    def test_should_pick_a_first_attempt_that_was_not_rerun(self) -> None:
        stale = run(attempt=1, updated_at=OLD)
        assert (
            choose([entry(1, "UNMERGEABLE")], lambda _: stale, no_gates, no_jobs, NOW)
            is not None
        )

    def test_should_pick_an_entry_whose_run_passed_long_ago(self) -> None:
        passed = run(conclusion="success", attempt=1, updated_at=OLD)
        assert (
            choose([entry(1, "UNMERGEABLE")], lambda _: passed, no_gates, no_jobs, NOW)
            is not None
        )

    def test_should_wait_after_a_rerun_that_just_passed(self) -> None:
        passed = run(conclusion="success", attempt=2, updated_at=RECENT)
        assert (
            choose([entry(1, "UNMERGEABLE")], lambda _: passed, no_gates, no_jobs, NOW)
            is None
        )

    def test_should_pick_a_recent_failed_rerun(self) -> None:
        failed = run(attempt=2, updated_at=RECENT)
        assert (
            choose([entry(1, "UNMERGEABLE")], lambda _: failed, no_gates, no_jobs, NOW)
            is not None
        )

    def test_should_pick_a_failed_gate_while_ci_runs(self) -> None:
        held = entry(1, "UNMERGEABLE")
        running = run(status="in_progress")
        gates = {"sha1": ["CodeQL gate"]}.__getitem__
        assert choose([held], lambda _: running, gates, no_jobs, NOW) == (held, None)

    def test_should_read_the_gates_of_only_the_first_unmergeable_entry(self) -> None:
        read: list[str] = []

        def gates_of(sha: str) -> list[str]:
            read.append(sha)
            return []

        entries = [entry(i, "MERGEABLE" if i < 3 else "UNMERGEABLE") for i in range(9)]
        choose(entries, lambda _: run(status="in_progress"), gates_of, no_jobs, NOW)
        assert read == ["sha3"]


class TestFailedGates:
    """Tests the gates read from a merge group commit."""

    @pytest.mark.parametrize("name", ["Review gate", "CodeQL gate"])
    def test_should_name_a_failed_gate(self, name: str) -> None:
        assert failed_gates(gate(name, "FAILURE")) == [name]

    def test_should_name_no_gate_without_a_status(self) -> None:
        assert failed_gates({"status": None, "checkSuites": None}) == []

    def test_should_name_no_gate_that_passed(self) -> None:
        assert failed_gates(gate("Review gate", "SUCCESS")) == []

    def test_should_name_no_gate_of_a_missing_commit(self) -> None:
        assert failed_gates(None) == []


class TestChooseRun:
    """Tests the choice of an entry by the CI run of its merge group."""

    def test_should_wait_for_an_entry_without_a_run(self) -> None:
        assert (
            choose([entry(1, "UNMERGEABLE")], lambda _: None, no_gates, no_jobs, NOW)
            is None
        )


class TestReason:
    """Tests the reason the line and the comment give."""

    def test_should_name_a_conflict(self) -> None:
        text = reason(None, [], [], [])
        assert text == "conflicts with main or an entry ahead"

    def test_should_name_a_failed_gate(self) -> None:
        assert reason(None, ["CodeQL gate"], [], []) == "`CodeQL gate` failed"

    def test_should_name_one_failed_job(self) -> None:
        text = reason(run(), [], ["Console / Test (1/3)"], [])
        assert text == "`Console / Test (1/3)` failed"

    def test_should_count_the_other_failed_jobs(self) -> None:
        text = reason(run(), [], ["A", "B", "C"], [])
        assert text == "`A` failed (+2 more)"

    def test_should_name_the_job_of_a_run_cancelled_after_it_failed(self) -> None:
        text = reason(run(conclusion="cancelled"), [], ["A"], [])
        assert text == "`A` failed"

    def test_should_give_the_real_conclusion_without_failed_jobs(self) -> None:
        text = reason(run(conclusion="startup_failure"), [], [], [])
        assert text == "CI ended `startup_failure`"

    def test_should_name_the_check_that_a_rerun_cannot_fix(self) -> None:
        checks = [Check("Console / Test (1/3)", "Check types")]
        text = reason(run(), [], ["Core / Test", "Console / Test (1/3)"], checks)
        assert text == (
            "`Console / Test (1/3)` failed (+1 more) at `Check types`, which a rerun "
            "cannot fix"
        )

    def test_should_name_another_check_when_ci_passed(self) -> None:
        text = reason(run(conclusion="success"), [], [], [])
        assert "another required check" in text


def job(
    name: str,
    conclusion: str | None,
    at: str | None,
    runner: int | None = 7,
    steps: list[tuple[str, str | None]] | None = None,
    id: int = 1,
) -> dict[str, Any]:
    return {
        "id": id,
        "name": name,
        "conclusion": conclusion,
        "runner_id": runner,
        "completed_at": at,
        "steps": [{"name": n, "conclusion": c} for n, c in steps or []],
    }


CONSOLE = "Console / Test (ubuntu-latest, 2/3)"
JOBS = [
    job(CONSOLE, "failure", "2026-12-07T06:20:00Z"),
    job("Core / Test (ubuntu-latest)", "cancelled", "2026-12-07T06:21:31Z"),
    job("OK", "failure", "2026-12-07T06:21:35Z"),
]


TIMEOUT = "The job has exceeded the maximum execution time of 30m0s\n"
CANCELED = "The run was canceled by @someone.\nThe operation was canceled.\n"


class TestFailedJobs:
    """Tests the jobs that the comment names."""

    def test_should_name_a_failed_job_but_not_one_cancelled_after_it(self) -> None:
        assert failed_jobs(JOBS, lambda _: "") == [CONSOLE]

    def test_should_name_a_job_that_timed_out_as_cancelled(self) -> None:
        timeout = job("Integration / driver", "cancelled", "2026-12-07T06:19:00Z", id=2)
        notes = {2: TIMEOUT}
        assert failed_jobs([*JOBS[1:], timeout], notes.__getitem__) == [
            "Integration / driver"
        ]

    def test_should_name_no_job_of_a_run_that_a_person_cancelled(self) -> None:
        first = job("Windows / Test", "cancelled", "2026-12-07T06:19:00Z", id=2)
        notes = {2: CANCELED}
        assert failed_jobs([*JOBS[1:], first], notes.__getitem__) == []


class TestInfraOnly:
    """Tests the failures that a rerun handles in place of a removal."""

    @pytest.mark.parametrize(
        "failed", [["Integration / Wait for turn"], ["Wait for turn"]]
    )
    def test_should_accept_only_infrastructure_jobs(self, failed: list[str]) -> None:
        assert infra_only(failed)

    @pytest.mark.parametrize(
        "failed",
        [
            [],
            ["Integration / Wait for turn", CONSOLE],
            ["Integration / Wait for turn (ubuntu)"],
            ["Wait for turn / Test"],
        ],
    )
    def test_should_reject_other_failures(self, failed: list[str]) -> None:
        assert not infra_only(failed)


TURN = "Integration / Wait for turn"


class FakeAPI:
    """Answers the `gh api` calls of a sweep and records the writes. Each run has the
    jobs in jobs, or JOBS, and each job has the annotations in notes."""

    def __init__(
        self,
        entries: list[dict[str, Any]],
        runs: dict[str, Any],
        jobs: dict[int, list[dict[str, Any]]] | None = None,
    ) -> None:
        self.entries = entries
        self.runs = runs
        self.jobs = jobs or {}
        self.writes: list[tuple[str, ...]] = []
        self.queued = False
        self.refuse: set[str] = set()
        self.comments: list[str] = []
        self.gates: dict[str, dict[str, Any]] = {}
        self.gate_reads: list[str] = []
        self.notes = ""

    def read(self, *args: str) -> str:
        path = args[0]
        if path == "graphql" and "object(oid" in args[2]:
            sha = args[-1].removeprefix("oid=")
            self.gate_reads.append(sha)
            commit = self.gates.get(sha, gate("Review gate", "SUCCESS"))
            return json.dumps({"data": {"repository": {"object": commit}}})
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
            run_id = int(path.split("/runs/")[1].split("/")[0])
            jobs = self.jobs.get(run_id, JOBS)
            return "".join(json.dumps(j) + "\n" for j in jobs)
        if "/annotations?" in path:
            return self.notes
        raise AssertionError(f"unexpected read: {args}")

    def write(self, *args: str) -> str:
        self.writes.append(args)
        kind = "comment"
        if args[0] == "graphql":
            kind = "dequeue"
        elif args[0].endswith("/rerun-failed-jobs"):
            kind = "rerun"
        if kind in self.refuse:
            raise subprocess.CalledProcessError(1, "gh")
        if kind == "comment":
            self.comments.append(args[-1].removeprefix("body="))
        return ""


def held() -> list[dict[str, Any]]:
    """Returns a stacked entry that holds the queue behind its parent."""
    parent = entry(1, "AWAITING_CHECKS", head="parent")
    return [parent, entry(2, "UNMERGEABLE", base="parent", mergeable="CONFLICTING")]


ORPHAN_BODY = (
    "body=<!-- queue:pull -->\nRemoved from the merge queue at position 2: it is "
    "stacked on `a`, and no pull request ahead of it in the queue has that branch, so "
    "it cannot merge. The pull requests stacked on it left the queue with it. If its "
    "parent merged, retarget it to `main`. If not, add its parent to the queue first. "
    "Then add it to the queue again."
)


class TestSweep:
    """Tests the removal and the comment."""

    def test_should_remove_and_comment_with_the_failed_job(self) -> None:
        api = FakeAPI([entry(1, "MERGEABLE"), entry(4, "UNMERGEABLE")], {"sha4": run()})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line == Line(
            f"Removed #10004: `{CONSOLE}` failed. {RUN_URL}43090120253", act=False
        )
        dequeue, comment = api.writes
        assert "dequeuePullRequest" in dequeue[2]
        assert dequeue[-1] == "id=PR_4"
        assert comment[0] == f"repos/{REPO}/issues/10004/comments"
        assert comment[-1] == (
            "body=<!-- queue:pull -->\nRemoved from the merge queue at position 4: "
            f"`{CONSOLE}` failed. See [run 43090120253]({RUN_URL}43090120253). Fix "
            "it, then add the pull request to the queue again."
        )

    def test_should_name_every_failed_job_in_the_comment(self) -> None:
        jobs = [
            job("A / Test", "failure", OLD),
            job("B / Test", "failure", OLD),
            job("C / Test", "success", OLD),
        ]
        api = FakeAPI([entry(4, "UNMERGEABLE")], {"sha4": run(id=7)}, {7: jobs})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line == Line(
            f"Removed #10004: `A / Test` failed (+1 more). {RUN_URL}7", act=False
        )
        _, comment = api.writes
        assert comment[-1] == (
            "body=<!-- queue:pull -->\nRemoved from the merge queue at position 4: "
            "`A / Test` failed (+1 more). Failed jobs: `A / Test`, `B / Test`. See "
            f"[run 7]({RUN_URL}7). Fix it, then add the pull request to the queue "
            "again."
        )

    def test_should_post_a_conflict_with_a_link_to_the_pull_request(self) -> None:
        api = FakeAPI([entry(1, "UNMERGEABLE", mergeable="CONFLICTING")], {})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line == Line(
            "Removed #10001: conflicts with main or an entry ahead. "
            f"https://github.com/{REPO}/pull/10001",
            act=False,
        )

    def test_should_remove_only_the_frontmost_failing_entry(self) -> None:
        api = FakeAPI(
            [entry(1, "UNMERGEABLE"), entry(2, "UNMERGEABLE")],
            {"sha1": run(), "sha2": run(id=2)},
        )
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith("Removed #10001:")
        dequeue, _ = api.writes
        assert dequeue[-1] == "id=PR_1"

    def test_should_remove_an_entry_whose_gate_failed(self) -> None:
        api = FakeAPI([entry(1, "MERGEABLE"), entry(2, "UNMERGEABLE")], {})
        api.gates["sha2"] = gate("CodeQL gate", "FAILURE")
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line == Line(
            "Removed #10002: `CodeQL gate` failed. "
            f"https://github.com/{REPO}/pull/10002",
            act=False,
        )
        assert api.gate_reads == ["sha2"]

    def test_should_read_the_gates_of_only_the_entry_it_checks(self) -> None:
        entries = [entry(i, "AWAITING_CHECKS") for i in range(1, 60)]
        api = FakeAPI([*entries, entry(60, "UNMERGEABLE")], {"sha60": run()})
        assert sweep(api.read, api.write, api.write, REPO, NOW) is not None
        assert api.gate_reads == ["sha60"]

    def test_should_comment_after_a_failed_dequeue_that_landed(self) -> None:
        api = FakeAPI([entry(4, "UNMERGEABLE")], {"sha4": run()})
        api.refuse = {"dequeue"}
        assert sweep(api.read, api.write, api.write, REPO, NOW) is not None
        assert len(api.writes) == 2

    def test_should_raise_after_a_failed_dequeue_that_did_not_land(self) -> None:
        api = FakeAPI([entry(4, "UNMERGEABLE")], {"sha4": run()})
        api.refuse = {"dequeue"}
        api.queued = True
        with pytest.raises(subprocess.CalledProcessError):
            sweep(api.read, api.write, api.write, REPO, NOW)
        assert len(api.writes) == 1

    def test_should_keep_the_line_when_the_comment_fails(self) -> None:
        api = FakeAPI([entry(4, "UNMERGEABLE")], {"sha4": run()})
        api.refuse = {"comment"}
        with pytest.raises(CommentFailed) as e:
            sweep(api.read, api.write, api.write, REPO, NOW)
        assert e.value.args[0].startswith("Removed #10004")

    def test_should_comment_once_on_a_stacked_entry_that_holds_the_queue(self) -> None:
        api = FakeAPI([*held(), entry(3, "UNMERGEABLE")], {})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.act
        assert line.text.startswith("#10002 holds the merge queue at position 2.")
        assert "`parent`" in line.text
        (comment,) = api.writes
        assert comment[0] == f"repos/{REPO}/issues/10002/comments"
        assert comment[-1].startswith(f"body=<!-- queue:stacked {OLD} -->")

    def test_should_stay_quiet_on_a_stacked_entry_it_already_flagged(self) -> None:
        api = FakeAPI(held(), {})
        assert sweep(api.read, api.write, api.write, REPO, NOW) is not None
        assert sweep(api.read, api.write, api.write, REPO, NOW) is None
        assert len(api.writes) == 1

    def test_should_flag_a_stacked_entry_again_after_it_reenters_the_queue(
        self,
    ) -> None:
        parent, child = held()
        api = FakeAPI([parent, child], {})
        assert sweep(api.read, api.write, api.write, REPO, NOW) is not None
        api.entries = [parent, {**child, "enqueuedAt": "2026-12-07T06:40:00Z"}]
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith("#10002 holds the merge queue")
        assert len(api.writes) == 2
        assert api.comments[-1].startswith(
            "<!-- queue:stacked 2026-12-07T06:40:00Z -->"
        )

    def test_should_keep_the_stack_line_when_its_comment_fails(self) -> None:
        api = FakeAPI(held(), {})
        api.refuse = {"comment"}
        with pytest.raises(CommentFailed) as e:
            sweep(api.read, api.write, api.write, REPO, NOW)
        assert e.value.args[0].startswith("#10002 holds the merge queue")

    def test_should_ignore_a_stacked_entry_behind_another_unmergeable_one(
        self,
    ) -> None:
        api = FakeAPI(
            [entry(1, "UNMERGEABLE"), entry(2, "UNMERGEABLE", base="parent")],
            {"sha1": run()},
        )
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith("Removed #10001")

    def test_should_skip_a_stacked_entry_while_its_parent_waits_ahead(self) -> None:
        parent = entry(9, "AWAITING_CHECKS", head="proxy")
        child = entry(10, "UNMERGEABLE", base="proxy", head="child")
        grandchild = entry(11, "UNMERGEABLE", base="child")
        api = FakeAPI([parent, child, grandchild], {})
        assert sweep(api.read, api.write, api.write, REPO, NOW) is None
        assert api.writes == []

    def test_should_skip_a_chain_of_three_while_its_root_waits(self) -> None:
        root = entry(1, "AWAITING_CHECKS", head="a")
        middle = entry(2, "UNMERGEABLE", base="a", head="b")
        leaf = entry(3, "UNMERGEABLE", base="b")
        api = FakeAPI([leaf, middle, root], {})
        assert sweep(api.read, api.write, api.write, REPO, NOW) is None
        assert api.writes == []

    def test_should_flag_a_stacked_entry_that_conflicts_with_its_parent(self) -> None:
        parent = entry(1, "AWAITING_CHECKS", head="a")
        child = entry(2, "UNMERGEABLE", base="a", mergeable="CONFLICTING")
        api = FakeAPI([parent, child], {})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith("#10002 holds the merge queue at position 2.")

    def test_should_skip_a_stack_that_waits_hours_for_a_build_slot(self) -> None:
        hours_ago = "2026-12-07T02:00:00Z"
        root = entry(20, "AWAITING_CHECKS", head="a", enqueued=hours_ago)
        child = entry(21, "UNMERGEABLE", base="a", enqueued=hours_ago)
        api = FakeAPI([root, child], {})
        assert sweep(api.read, api.write, api.write, REPO, NOW) is None
        assert api.writes == []

    def test_should_skip_a_stack_whose_root_started_to_build_recently(self) -> None:
        root = entry(1, "AWAITING_CHECKS", head="a", enqueued="2026-12-07T02:00:00Z")
        child = entry(2, "UNMERGEABLE", base="a", enqueued="2026-12-07T02:00:00Z")
        building = run(status="in_progress", conclusion="", started=RECENT)
        api = FakeAPI([root, child], {"sha1": building})
        assert sweep(api.read, api.write, api.write, REPO, NOW) is None
        assert api.writes == []

    def test_should_skip_a_stack_whose_root_run_waits_for_groups_ahead(
        self,
    ) -> None:
        root = entry(1, "AWAITING_CHECKS", head="a")
        child = entry(2, "UNMERGEABLE", base="a")
        building = run(
            status="in_progress", conclusion="", started="2026-12-07T02:00:00Z"
        )
        api = FakeAPI([root, child], {"sha1": building})
        assert sweep(api.read, api.write, api.write, REPO, NOW) is None
        assert api.writes == []

    def test_should_flag_a_stack_whose_root_builds_past_the_limit(self) -> None:
        root = entry(1, "AWAITING_CHECKS", head="a")
        child = entry(2, "UNMERGEABLE", base="a")
        building = run(
            status="in_progress", conclusion="", started="2026-12-06T23:00:00Z"
        )
        api = FakeAPI([root, child], {"sha1": building})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith("#10002 holds the merge queue at position 2.")

    def test_should_remove_an_orphaned_entry_behind_a_waiting_stack(self) -> None:
        parent = entry(1, "AWAITING_CHECKS", head="a")
        child = entry(2, "UNMERGEABLE", base="a")
        broken = entry(3, "UNMERGEABLE", base="gone")
        api = FakeAPI([parent, child, broken], {})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith(
            "Removed #10003: no parent ahead of it in the queue."
        )
        dequeue, _ = api.writes
        assert dequeue[-1] == "id=PR_3"

    def test_should_remove_and_comment_on_a_stacked_entry_whose_parent_left(
        self,
    ) -> None:
        api = FakeAPI([entry(1, "MERGEABLE"), entry(2, "UNMERGEABLE", base="a")], {})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line == Line(
            "Removed #10002: no parent ahead of it in the queue. "
            f"https://github.com/{REPO}/pull/10002",
            act=False,
        )
        dequeue, comment = api.writes
        assert "dequeuePullRequest" in dequeue[2]
        assert dequeue[-1] == "id=PR_2"
        assert comment[0] == f"repos/{REPO}/issues/10002/comments"
        assert comment[-1] == ORPHAN_BODY
        assert api.gate_reads == []

    def test_should_remove_an_orphan_that_also_conflicts(self) -> None:
        orphan = entry(2, "UNMERGEABLE", base="a", mergeable="CONFLICTING")
        api = FakeAPI([orphan], {})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith(
            "Removed #10002: no parent ahead of it in the queue."
        )

    def test_should_remove_a_stacked_entry_whose_parent_is_behind_it(self) -> None:
        child = entry(2, "UNMERGEABLE", base="a")
        parent = entry(3, "AWAITING_CHECKS", head="a")
        api = FakeAPI([child, parent], {})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith(
            "Removed #10002: no parent ahead of it in the queue."
        )

    def test_should_flag_an_orphan_whose_dequeue_is_refused(self) -> None:
        api = FakeAPI([entry(2, "UNMERGEABLE", base="a")], {})
        api.refuse = {"dequeue"}
        api.queued = True
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.act
        assert line.text.startswith("#10002 holds the merge queue at position 2.")
        dequeue, comment = api.writes
        assert dequeue[-1] == "id=PR_2"
        assert comment[-1].startswith(f"body=<!-- queue:stacked {OLD} -->")

    def test_should_stay_quiet_on_a_refused_orphan_it_already_flagged(self) -> None:
        api = FakeAPI([entry(2, "UNMERGEABLE", base="a")], {})
        api.refuse = {"dequeue"}
        api.queued = True
        assert sweep(api.read, api.write, api.write, REPO, NOW) is not None
        assert sweep(api.read, api.write, api.write, REPO, NOW) is None
        assert [w[0] for w in api.writes] == [
            "graphql",
            f"repos/{REPO}/issues/10002/comments",
            "graphql",
        ]

    def test_should_comment_on_an_orphan_whose_failed_dequeue_landed(self) -> None:
        api = FakeAPI([entry(2, "UNMERGEABLE", base="a")], {})
        api.refuse = {"dequeue"}
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert not line.act
        assert api.comments[-1] == ORPHAN_BODY.removeprefix("body=")

    def test_should_flag_a_stacked_entry_whose_grandparent_left(self) -> None:
        parent = entry(1, "AWAITING_CHECKS", base="gone", head="a")
        child = entry(2, "UNMERGEABLE", base="a")
        api = FakeAPI([parent, child], {})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith("#10002 holds the merge queue at position 2.")

    @pytest.mark.parametrize("attempt", [1, 2])
    def test_should_rerun_a_run_where_only_an_infrastructure_job_failed(
        self, attempt: int
    ) -> None:
        jobs = [job(TURN, "failure", OLD), job("Core / Test", "cancelled", OLD)]
        api = FakeAPI(
            [entry(4, "UNMERGEABLE")], {"sha4": run(id=7, attempt=attempt)}, {7: jobs}
        )
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line == Line(
            f"Reran the failed jobs of #10004: `{TURN}` failed. {RUN_URL}7", act=False
        )
        assert api.writes == [
            (f"repos/{REPO}/actions/runs/7/rerun-failed-jobs", "-X", "POST")
        ]
        assert api.gate_reads == ["sha4"]

    @pytest.mark.parametrize(
        ("notes", "start"),
        [
            (TIMEOUT, f"Reran the failed jobs of #10004: `{TURN}` failed."),
            (CANCELED, "Removed #10004: CI ended `cancelled`."),
        ],
        ids=["timeout", "person"],
    )
    def test_should_rerun_a_cancelled_infrastructure_job_only_after_a_timeout(
        self, notes: str, start: str
    ) -> None:
        api = FakeAPI(
            [entry(4, "UNMERGEABLE")],
            {"sha4": run(id=7, conclusion="cancelled")},
            {7: [job(TURN, "cancelled", OLD)]},
        )
        api.notes = notes
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith(start)

    def test_should_remove_after_the_last_infrastructure_rerun(self) -> None:
        jobs = [job(TURN, "failure", OLD)]
        attempt = pull_unmergeable.MAX_ATTEMPTS
        api = FakeAPI(
            [entry(4, "UNMERGEABLE")], {"sha4": run(id=7, attempt=attempt)}, {7: jobs}
        )
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith(f"Removed #10004: `{TURN}` failed.")

    def test_should_remove_when_a_test_failed_with_the_infrastructure_job(
        self,
    ) -> None:
        jobs = [job(TURN, "failure", OLD), job(CONSOLE, "failure", OLD)]
        api = FakeAPI([entry(4, "UNMERGEABLE")], {"sha4": run(id=7)}, {7: jobs})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith("Removed #10004:")
        dequeue, _ = api.writes
        assert dequeue[-1] == "id=PR_4"

    def test_should_remove_an_unmergeable_root_before_its_stack(self) -> None:
        root = entry(1, "UNMERGEABLE", head="a")
        child = entry(2, "UNMERGEABLE", base="a")
        api = FakeAPI([root, child], {"sha1": run()})
        line = sweep(api.read, api.write, api.write, REPO, NOW)
        assert line is not None
        assert line.text.startswith("Removed #10001")
        dequeue, _ = api.writes
        assert dequeue[-1] == "id=PR_1"

    def test_should_write_nothing_when_no_entry_is_chosen(self) -> None:
        api = FakeAPI([entry(1, "AWAITING_CHECKS")], {})
        assert sweep(api.read, api.write, api.write, REPO, NOW) is None
        assert api.writes == []


SPELLING = "Spelling"
STEP = "Check spelling"


def spelling(conclusion: str | None) -> list[dict[str, Any]]:
    return [job(SPELLING, conclusion, OLD, steps=[(STEP, conclusion)])]


class TestStableFailure:
    """Tests the removal of an entry whose merge group failed a check that no rerun
    fixes. The run of the last entry just failed its first attempt."""

    def api(self, *ahead: tuple[dict[str, Any], list[dict[str, Any]]]) -> FakeAPI:
        """Returns a queue of the run and jobs of each entry in ahead, and a last entry
        that failed the spelling check."""
        failed = run(attempt=1, updated_at=RECENT, conclusion="cancelled")
        groups = [*ahead, (failed, spelling("failure"))]
        last = len(groups)
        return FakeAPI(
            [
                entry(i, "UNMERGEABLE" if i == last else "AWAITING_CHECKS")
                for i in range(1, last + 1)
            ],
            {f"sha{i}": {**r, "id": i} for i, (r, _) in enumerate(groups, 1)},
            {i: jobs for i, (_, jobs) in enumerate(groups, 1)},
        )

    def sweep(self, api: FakeAPI) -> Line | None:
        return sweep(api.read, api.write, api.write, REPO, NOW)

    building = run(status="in_progress", conclusion="", attempt=1)

    def test_should_remove_the_first_entry_at_once_and_name_the_check(self) -> None:
        api = self.api()
        assert self.sweep(api) is not None
        dequeue, comment = api.writes
        assert dequeue[-1] == "id=PR_1"
        assert comment[-1] == (
            "body=<!-- queue:pull -->\nRemoved from the merge queue at position 1: "
            f"`Spelling` failed at `Check spelling`, which a rerun cannot fix. See "
            f"[run 1]({RUN_URL}43090120253). Fix it, then add the pull request to the "
            "queue again."
        )

    def test_should_remove_when_the_group_ahead_passed_the_check(self) -> None:
        api = self.api((self.building, spelling("success")))
        assert self.sweep(api) is not None
        assert api.writes[0][-1] == "id=PR_2"

    @pytest.mark.parametrize("ahead", ["failure", None])
    def test_should_wait_while_the_group_ahead_can_be_the_cause(
        self, ahead: str | None
    ) -> None:
        api = self.api((self.building, spelling(ahead)))
        assert self.sweep(api) is None
        assert api.writes == []

    def test_should_wait_for_the_group_ahead_past_the_rerun_wait(self) -> None:
        api = self.api((self.building, spelling(None)))
        api.runs["sha2"]["updated_at"] = OLD
        assert self.sweep(api) is None

    def test_should_wait_when_the_group_ahead_failed_another_stable_check(self) -> None:
        lint = job("Knip", "failure", OLD, steps=[("Check unused code", "failure")])
        api = self.api((self.building, [*spelling("success"), lint]))
        assert self.sweep(api) is None

    def test_should_wait_when_the_group_ahead_has_no_run(self) -> None:
        api = self.api((self.building, []))
        api.runs["sha1"] = None
        assert self.sweep(api) is None

    def test_should_look_past_a_group_that_skipped_the_check(self) -> None:
        skipped = [job(SPELLING, "skipped", OLD)]
        api = self.api((self.building, spelling("failure")), (self.building, skipped))
        assert self.sweep(api) is None

    def test_should_remove_when_every_group_ahead_skipped_the_check(self) -> None:
        api = self.api((self.building, [job(SPELLING, "skipped", OLD)]))
        assert self.sweep(api) is not None
        assert api.writes[0][-1] == "id=PR_2"

    def test_should_remove_the_entry_at_fault_when_two_groups_fail(self) -> None:
        api = self.api((run(attempt=1, updated_at=RECENT), spelling("failure")))
        api.entries[0]["state"] = "UNMERGEABLE"
        assert self.sweep(api) is not None
        assert api.writes[0][-1] == "id=PR_1"

    def test_should_keep_the_wait_for_a_failure_in_a_setup_step(self) -> None:
        api = self.api()
        steps: list[tuple[str, str | None]] = [("Checkout repository", "failure")]
        api.jobs[1] = [job(SPELLING, "failure", OLD, steps=steps)]
        assert self.sweep(api) is None


class TestMain:
    """Tests the entry point, which reads with retries and writes once."""

    @pytest.fixture(autouse=True)
    def env(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setenv("RERUN_TOKEN", "rerun-token")

    def serve(self, monkeypatch: pytest.MonkeyPatch, api: FakeAPI) -> list[Any]:
        """Serves the calls of main from api, and returns the retry and token of each
        call."""
        calls: list[Any] = []

        def gh(*args: str, retry: bool, token: str | None = None) -> str:
            calls.append((retry, token))
            return api.read(*args) if retry else api.write(*args)

        monkeypatch.setattr(pull_unmergeable, "_gh", gh)
        return calls

    def test_should_log_a_removal_but_not_print_it_for_slack(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        api = FakeAPI([entry(1, "UNMERGEABLE", mergeable="CONFLICTING")], {})
        calls = self.serve(monkeypatch, api)
        pull_unmergeable.main()
        out = capsys.readouterr()
        assert out.out == ""
        assert out.err.startswith("Removed #10001")
        assert calls == [(True, None), (True, None), (False, None), (False, None)]

    def test_should_print_a_stacked_entry_that_holds_the_queue_for_slack(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        self.serve(monkeypatch, FakeAPI(held(), {}))
        pull_unmergeable.main()
        assert capsys.readouterr().out.startswith("#10002 holds the merge queue")

    def test_should_rerun_with_the_rerun_token_and_print_nothing_for_slack(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        jobs = [job(TURN, "failure", OLD)]
        api = FakeAPI([entry(4, "UNMERGEABLE")], {"sha4": run(id=7)}, {7: jobs})
        calls = self.serve(monkeypatch, api)
        pull_unmergeable.main()
        assert capsys.readouterr().out == ""
        assert calls[-1] == (False, "rerun-token")

    def test_should_print_the_line_and_fail_when_the_comment_fails(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        api = FakeAPI([entry(1, "UNMERGEABLE", mergeable="CONFLICTING")], {})
        api.refuse = {"comment"}
        self.serve(monkeypatch, api)
        with pytest.raises(SystemExit):
            pull_unmergeable.main()
        assert capsys.readouterr().out.startswith("Removed #10001")

    def test_should_print_nothing_without_a_removal(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        self.serve(monkeypatch, FakeAPI([], {}))
        pull_unmergeable.main()
        assert capsys.readouterr() == ("", "")


def test_gh_should_call_gh_api_without_retries(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    gh = FakeGH(tmp_path)
    gh.serve("api graphql", {"ok": True})
    monkeypatch.setenv("PATH", stub_env(gh.bin_dir)["PATH"])
    assert json.loads(pull_unmergeable._gh("graphql", retry=False)) == {"ok": True}
    assert gh.calls() == [["api", "graphql"]]


@pytest.mark.parametrize(
    ("token", "seen"), [("rerun-token", "rerun-token"), (None, "job-token")]
)
def test_gh_should_send_the_given_token_as_gh_token(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, token: str | None, seen: str
) -> None:
    gh = FakeGH(tmp_path)
    gh.serve("api */rerun-failed-jobs", {})
    # A shim in front of the fake gh records the GH_TOKEN of each call.
    tokens = tmp_path / "tokens"
    shim = (
        f'#!/usr/bin/env bash\nprintf "%s\\n" "$GH_TOKEN" >> "{tokens}"\n'
        f'exec "{gh.bin_dir}/gh" "$@"\n'
    )
    shim_dir = write_stubs(tmp_path / "shim", {"gh": shim})
    monkeypatch.setenv("PATH", stub_env(shim_dir)["PATH"])
    monkeypatch.setenv("GH_TOKEN", "job-token")
    pull_unmergeable._gh(
        "repos/o/r/actions/runs/7/rerun-failed-jobs", retry=False, token=token
    )
    assert tokens.read_text().splitlines() == [seen]
    assert gh.calls() == [["api", "repos/o/r/actions/runs/7/rerun-failed-jobs"]]


def test_queue_query_should_read_no_checks_of_each_entry() -> None:
    """The checks of each entry exceed the resource limits of GitHub in a long
    queue."""
    assert "checkSuites" not in QUERY
    assert "checkRuns" not in QUERY
    assert "status" not in QUERY


def test_relay_queue_should_post_the_lines_of_every_run() -> None:
    """Merge - Rerun dispatches the workflow, and no later run prints the lines of that
    run again."""
    path = Path(__file__).parents[2] / "workflows" / "relay.queue.yaml"
    steps = yaml.safe_load(path.read_text())["jobs"]["requeue"]["steps"]
    post = next(s for s in steps if s["name"] == "Post the lines to Slack")
    assert post["if"] == "${{ always() }}"
