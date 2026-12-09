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
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH

import pull_unmergeable
from pull_unmergeable import choose, reason, sweep

REPO = "synnaxlabs/synnax"
NOW = datetime(2026, 12, 7, 7, 0, tzinfo=UTC)
OLD = "2026-12-07T06:30:00Z"
RECENT = "2026-12-07T06:55:00Z"


def entry(position: int, state: str, *, mergeable: str = "MERGEABLE") -> dict[str, Any]:
    return {
        "position": position,
        "state": state,
        "pullRequest": {
            "id": f"PR_{position}",
            "number": 10000 + position,
            "mergeable": mergeable,
        },
        "headCommit": {"oid": f"sha{position}"},
    }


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

    def test_should_pick_an_entry_whose_run_passed(self) -> None:
        passed = run(conclusion="success", attempt=1, updated_at=RECENT)
        assert choose([entry(1, "UNMERGEABLE")], lambda _: passed, NOW) is not None

    def test_should_wait_for_an_entry_without_a_run(self) -> None:
        assert choose([entry(1, "UNMERGEABLE")], lambda _: None, NOW) is None


class TestReason:
    """Tests the reason the comment gives."""

    def test_should_name_a_conflict(self) -> None:
        assert "conflicts" in reason(None, [])

    def test_should_name_the_failed_jobs(self) -> None:
        text = reason(run(), ["Console / Test (ubuntu-latest, 2/3)"])
        assert "`Console / Test (ubuntu-latest, 2/3)`" in text
        assert "attempt 2" in text

    def test_should_name_another_check_when_ci_passed(self) -> None:
        assert "Review gate" in reason(run(conclusion="success"), [])


class FakeAPI:
    """Answers the `gh api` calls of a sweep and records the writes."""

    def __init__(self, entries: list[dict[str, Any]], runs: dict[str, Any]) -> None:
        self.entries = entries
        self.runs = runs
        self.writes: list[tuple[str, ...]] = []

    def read(self, *args: str) -> str:
        path = args[0]
        if path == "graphql":
            nodes = {"nodes": self.entries}
            queue = {"mergeQueue": {"entries": nodes}}
            return json.dumps({"data": {"repository": queue}})
        if "/workflows/ci.yaml/runs" in path:
            sha = path.split("head_sha=")[1].split("&")[0]
            return json.dumps(self.runs.get(sha))
        if path.endswith("/jobs?filter=latest&per_page=100"):
            jobs = [
                {
                    "name": "Console / Test (ubuntu-latest, 2/3)",
                    "conclusion": "failure",
                },
                {"name": "Core / Test (ubuntu-latest)", "conclusion": "cancelled"},
                {"name": "Fail fast", "conclusion": "failure"},
                {"name": "OK", "conclusion": "failure"},
            ]
            return "".join(json.dumps(j) + "\n" for j in jobs)
        raise AssertionError(f"unexpected read: {args}")

    def write(self, *args: str) -> str:
        self.writes.append(args)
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
