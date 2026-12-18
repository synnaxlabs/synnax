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
import os
import re
from collections import defaultdict, deque
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH, write_stubs

from agent import pr_board
from agent.pr_board import Cache, RateLimited, Transient, Unreachable

# A fetch of PRs 10746, 10731, 4335, and 10758 recorded from GitHub: the first page of
# each PR, the second page of each rollup, then a second read of mergeable. The
# recording keeps few checks and files, and replaces titles, bodies, and logins.
FIXTURE = Path(__file__).parent / "fixtures" / "pr_board" / "fetch.json"
ALIAS = re.compile(r"(\w+):pullRequest\(")


class FakeGitHub:
    """Answers each GraphQL query from recorded responses, by the alias of each pull
    request in the query, so the order of the aliases does not matter."""

    def __init__(self, responses: list[dict[str, Any]]) -> None:
        self.pages: dict[str, deque[Any]] = defaultdict(deque)
        for data in responses:
            for alias, pr in data["repository"].items():
                self.pages[alias].append(pr)
        self.queries: list[str] = []
        self.searches: deque[dict[str, Any]] = deque()

    def __call__(self, query: str) -> dict[str, Any]:
        self.queries.append(query)
        if query.startswith("{search"):
            return {"search": self.searches.popleft()}
        repo = {alias: self.pages[alias].popleft() for alias in ALIAS.findall(query)}
        return {"repository": repo, "rateLimit": {"cost": 1}}


def recorded() -> list[dict[str, Any]]:
    data: list[dict[str, Any]] = json.loads(FIXTURE.read_text())
    return data


def raw() -> dict[int, dict[str, Any]]:
    """The fetched pull requests, paged and with mergeable read again."""
    return pr_board.fetch(
        [10746, 10731, 4335, 10758], FakeGitHub(recorded()), sleep=no_sleep
    )


def no_sleep(_: float) -> None:
    pass


class Clock:
    def __init__(self) -> None:
        self.now = 1000.0

    def __call__(self) -> float:
        return self.now


class TestFetch:
    """Tests for reading pull requests with every connection paged to its end."""

    def test_it_pages_each_rollup_to_its_end(self) -> None:
        pages = recorded()
        first = list(_contexts(pages[0]["repository"]["p10746"]))
        second = list(_contexts(pages[1]["repository"]["p10746_contexts"]))
        gh = FakeGitHub(pages)
        prs = pr_board.fetch([10746, 10731, 4335, 10758], gh, sleep=no_sleep)
        assert _contexts(prs[10746]) == first + second
        rollup = prs[10746]["commits"]["nodes"][0]["commit"]["statusCheckRollup"]
        assert rollup["contexts"]["pageInfo"]["hasNextPage"] is False
        assert 'after:"' in gh.queries[1]

    def test_it_pages_review_threads(self) -> None:
        responses = recorded()
        first = responses[0]["repository"]["p10731"]["reviewThreads"]
        rest = {"pageInfo": {"hasNextPage": False, "endCursor": "c2"}}
        rest["nodes"] = first["nodes"][2:]
        first["nodes"] = first["nodes"][:2]
        first["pageInfo"] = {"hasNextPage": True, "endCursor": "c1"}
        responses.append(
            {"repository": {"p10731_reviewThreads": {"reviewThreads": rest}}}
        )
        gh = FakeGitHub(responses)
        prs = pr_board.fetch([10746, 10731, 4335, 10758], gh, sleep=no_sleep)
        assert len(prs[10731]["reviewThreads"]["nodes"]) == 5
        assert any('reviewThreads(first:100,after:"c1")' in q for q in gh.queries)

    def test_it_reads_an_unknown_mergeable_again_after_a_wait(self) -> None:
        waits: list[float] = []
        prs = pr_board.fetch(
            [10746, 10731, 4335, 10758], FakeGitHub(recorded()), sleep=waits.append
        )
        assert waits == [pr_board.MERGEABLE_WAIT]
        # A merged PR keeps UNKNOWN: only open ones are read again.
        assert prs[10746]["mergeable"] == "UNKNOWN"

    def test_it_leaves_out_a_number_that_names_no_pull_request(self) -> None:
        gh = FakeGitHub([{"repository": {"p1": None}}])
        assert pr_board.fetch([1], gh, sleep=no_sleep) == {}

    def test_a_rollup_gone_on_a_later_page_raises(self) -> None:
        # A push between the reads leaves the new head with no rollup.
        pages = recorded()
        pages[1]["repository"]["p10746_contexts"]["commits"]["nodes"][0]["commit"][
            "statusCheckRollup"
        ] = None
        with pytest.raises(RuntimeError, match="#10746 lost its contexts"):
            pr_board.fetch(
                [10746, 10731, 4335, 10758], FakeGitHub(pages), sleep=no_sleep
            )

    def test_a_board_gives_error_rows_for_a_rollup_gone_on_a_later_page(
        self, tmp_path: Path
    ) -> None:
        pages = recorded()
        pages[1]["repository"]["p10746_contexts"]["commits"]["nodes"] = []
        rows = pr_board.board(
            [10746, 10731], query=FakeGitHub(pages), cache=Cache(tmp_path)
        )
        assert [r["error"] for r in rows] == [
            "could not read: #10746 lost its contexts while paging"
        ] * 2

    def test_it_batches_pull_requests_into_one_query_per_batch(self) -> None:
        numbers = list(range(1, 2 * pr_board.BATCH + 1))
        gh = FakeGitHub([{"repository": {f"p{n}": None for n in numbers}}])
        pr_board.fetch(numbers, gh, sleep=no_sleep)
        assert len(gh.queries) == 2


class TestSummarize:
    """Tests for the board fields and readiness of one pull request."""

    def test_a_merged_pull_request_is_not_ready_and_has_no_blockers(self) -> None:
        s = pr_board.summarize(raw()[10746])
        assert s["merged"] is True
        assert s["ready"] is False
        assert s["blockers"] == []

    def test_a_score_below_5_and_open_threads_block(self) -> None:
        s = pr_board.summarize(raw()[10731])
        assert s["sedosaur"]["score"] == 4
        assert s["sedosaur"]["on_head"] is True
        assert s["threads"] == 5
        assert s["blockers"] == ["Sedosaur 4/5", "5 open threads"]
        assert s["auto_merge"] is True

    def test_conflicts_block_and_a_ui_pull_request_with_images_has_screenshots(
        self,
    ) -> None:
        s = pr_board.summarize(raw()[4335])
        assert s["conflicts"] is True
        assert s["ui"] is True
        assert s["screenshots"] is True
        assert s["blockers"] == ["conflicts"]
        assert s["stack"] == {"number": 7705, "open": [4335, 7887, 7888, 7889]}

    def test_a_queued_pull_request_with_5_of_5_and_green_ci_is_ready(self) -> None:
        s = pr_board.summarize(raw()[10758])
        assert s["queue"] == {"position": 15, "state": "awaiting_checks"}
        assert s["checks"]["ci"] == "pass"
        assert s["checks"]["gate"]["state"] == "success"
        assert s["tier"] == "review/human"
        assert s["ready"] is True

    def test_a_ui_pull_request_with_only_bot_badges_needs_screenshots(self) -> None:
        pr = raw()[4335]
        pr["mergeable"] = "MERGEABLE"
        pr["body"] = re.sub(r"!\[[^\]]*\]\([^)]*\)", "", pr["body"])
        s = pr_board.summarize(pr)
        assert s["screenshots"] is False
        assert s["blockers"] == ["screenshots"]

    @pytest.mark.parametrize(
        ("path", "ui"),
        [
            ("pluto/src/telem/aether/remote.bench.ts", False),
            ("console/src/schematic/Schematic.spec.tsx", False),
            ("lyra/src/testutil/render.tsx", False),
            ("console/src/app/settings/testutil.tsx", False),
            ("pluto/src/button/Button.tsx", True),
        ],
    )
    def test_only_a_file_that_ships_to_a_user_is_ui(self, path: str, ui: bool) -> None:
        pr = raw()[4335]
        pr["files"]["nodes"] = [{"path": path}]
        assert pr_board.summarize(pr)["ui"] is ui

    def test_a_score_of_an_older_commit_is_not_on_the_head(self) -> None:
        pr = raw()[10758]
        pr["headRefOid"] = "f" * 40
        s = pr_board.summarize(pr)
        assert s["sedosaur"]["score"] == 5
        assert s["sedosaur"]["on_head"] is False
        assert s["blockers"] == ["Sedosaur pending"]

    def test_a_score_of_another_base_does_not_count(self) -> None:
        pr = raw()[10758]
        pr["baseRefName"] = "release/0.62"
        s = pr_board.summarize(pr)
        assert s["sedosaur"]["score"] is None

    def test_a_failed_ok_check_fails_ci(self) -> None:
        pr = raw()[10758]
        for c in _contexts(pr):
            if c.get("name") == "OK":
                c["conclusion"] = "FAILURE"
        s = pr_board.summarize(pr)
        assert s["checks"]["ci"] == "fail"
        assert "OK" in s["checks"]["failed"]
        assert s["blockers"] == ["CI failing"]

    def test_a_newer_rerun_replaces_a_failed_run(self) -> None:
        pr = raw()[10758]
        ok = next(c for c in _contexts(pr) if c.get("name") == "OK")
        old = {
            **copy.deepcopy(ok),
            "conclusion": "FAILURE",
            "startedAt": "2000-01-01T00:00:00Z",
        }
        _contexts(pr).insert(0, old)
        assert pr_board.summarize(pr)["checks"]["ci"] == "pass"

    def test_a_running_ok_check_is_pending(self) -> None:
        pr = raw()[10758]
        for c in _contexts(pr):
            if c.get("name") == "OK":
                c["status"] = "IN_PROGRESS"
        assert pr_board.summarize(pr)["checks"]["ci"] == "pending"

    def test_a_required_check_that_still_runs_is_not_a_pass(self) -> None:
        pr = raw()[10758]
        for c in _contexts(pr):
            if c.get("name") == "CodeQL gate":
                c["status"] = "IN_PROGRESS"
        s = pr_board.summarize(pr)
        assert s["checks"]["ci"] == "pending"
        assert s["ready"] is False

    def test_a_running_sedosaur_review_is_a_wait(self) -> None:
        pr = raw()[10758]
        pr["mergeQueueEntry"] = None
        _runs(pr, 0).append(_run("10758:main", None, "2026-12-10T00:00:00Z"))
        s = pr_board.summarize(pr)
        assert s["sedosaur"]["conclusion"] == "queued"
        assert "Sedosaur pending" in s["blockers"]
        assert "#10758" not in pr_board.todo([s])

    def test_the_head_run_wins_over_a_newer_run_on_an_older_commit(self) -> None:
        pr = raw()[10758]
        newer = _run("10758:main", 3, "2027-01-01T00:00:00Z")
        suite = {"app": {"slug": "sedosaur"}, "checkRuns": {"nodes": [newer]}}
        old = {"commit": {"oid": "a" * 40, "checkSuites": {"nodes": [suite]}}}
        pr["reviewed"]["nodes"].insert(0, old)
        s = pr_board.summarize(pr)["sedosaur"]
        assert (s["score"], s["on_head"]) == (5, True)

    def test_a_run_of_another_key_or_none_does_not_count(self) -> None:
        pr = raw()[10758]
        _runs(pr, 0)[0]["externalId"] = None
        assert pr_board.summarize(pr)["sedosaur"]["score"] is None

    def test_an_approval_of_an_older_head_does_not_count(self) -> None:
        pr = raw()[10758]
        pr["latestOpinionatedReviews"]["nodes"] = [
            {
                "state": "APPROVED",
                "author": {"login": "reviewer", "__typename": "User"},
                "commit": {"oid": "a" * 40},
            }
        ]
        assert pr_board.summarize(pr)["approvals"] == []

    def test_an_approved_human_pull_request_waits_on_its_merge(self) -> None:
        pr = raw()[10758]
        pr["mergeQueueEntry"] = None
        pr["latestOpinionatedReviews"]["nodes"] = [
            {
                "state": "APPROVED",
                "author": {"login": "reviewer", "__typename": "User"},
                "commit": {"oid": pr["headRefOid"]},
            }
        ]
        s = pr_board.summarize(pr)
        s["blockers"], s["ready"] = [], True
        assert "Review #10758" not in pr_board.todo([s])
        assert pr_board.render_markdown([s]).count("| merge |") == 1

    def test_no_tier_label_draft_and_changes_requested_block(self) -> None:
        pr = raw()[10758]
        pr["labels"]["nodes"] = []
        pr["isDraft"] = True
        pr["mergeQueueEntry"] = None
        pr["mergeable"] = "MERGEABLE"
        pr["latestOpinionatedReviews"]["nodes"] = [
            {
                "state": "CHANGES_REQUESTED",
                "author": {"login": "reviewer", "__typename": "User"},
                "commit": {"oid": pr["headRefOid"]},
            }
        ]
        s = pr_board.summarize(pr)
        assert s["changes_requested"] == ["reviewer"]
        assert s["blockers"] == [
            "draft",
            "no tier label",
            "changes requested",
        ]


def _runs(pr: dict[str, Any], commit: int) -> list[dict[str, Any]]:
    """The Sedosaur runs of one commit of the recorded PR."""
    node = pr["reviewed"]["nodes"][commit]["commit"]
    runs: list[dict[str, Any]] = node["checkSuites"]["nodes"][0]["checkRuns"]["nodes"]
    return runs


def _run(key: str, score: int | None, started: str) -> dict[str, Any]:
    """A Sedosaur run: scored when score is set, else queued."""
    if score is None:
        return {
            "title": None,
            "conclusion": None,
            "status": "QUEUED",
            "startedAt": None,
            "externalId": key,
        }
    return {
        "title": f"Confidence Score: {score}/5",
        "conclusion": "SUCCESS",
        "status": "COMPLETED",
        "startedAt": started,
        "externalId": key,
    }


def _rollup(pr: dict[str, Any]) -> dict[str, Any]:
    conn: dict[str, Any] = pr["commits"]["nodes"][0]["commit"]["statusCheckRollup"][
        "contexts"
    ]
    return conn


def _contexts(pr: dict[str, Any]) -> list[dict[str, Any]]:
    nodes: list[dict[str, Any]] = _rollup(pr)["nodes"]
    return nodes


class TestBoard:
    """Tests for the cached board that many sessions share."""

    def test_a_fresh_cache_entry_needs_no_query(self, tmp_path: Path) -> None:
        clock = Clock()
        cache = Cache(tmp_path, clock=clock)
        gh = FakeGitHub(recorded())
        first = pr_board.board([10758, 4335], query=gh, cache=cache, sleep=no_sleep)
        count = len(gh.queries)
        clock.now += 30
        second = pr_board.board([4335, 10758], query=gh, cache=cache, sleep=no_sleep)
        assert len(gh.queries) == count
        assert [s["number"] for s in first] == [4335, 10758]
        assert second == first

    def test_an_old_cache_entry_is_fetched_again(self, tmp_path: Path) -> None:
        clock = Clock()
        cache = Cache(tmp_path, clock=clock)
        gh = FakeGitHub(recorded() + recorded())
        pr_board.board([10746], query=gh, cache=cache, sleep=no_sleep)
        count = len(gh.queries)
        clock.now += pr_board.MAX_AGE + 1
        pr_board.board([10746], query=gh, cache=cache, sleep=no_sleep)
        assert len(gh.queries) > count

    def test_a_transient_failure_serves_the_stale_cache(self, tmp_path: Path) -> None:
        clock = Clock()
        cache = Cache(tmp_path, clock=clock)
        pr_board.board([10746], query=FakeGitHub(recorded()), cache=cache)
        clock.now += 3600

        def limited(_: str) -> dict[str, Any]:
            raise Transient("API rate limit exceeded")

        [s] = pr_board.board([10746], query=limited, cache=cache)
        assert s["stale"] is True

    def test_a_stale_row_is_never_ready_or_asked_for(self, tmp_path: Path) -> None:
        clock = Clock()
        cache = Cache(tmp_path, clock=clock)
        ready = {**pr_board.summarize(raw()[10758]), "queued": False, "queue": None}
        cache.put(ready)
        clock.now += 3600

        def limited(_: str) -> dict[str, Any]:
            raise Transient("API rate limit exceeded")

        [s] = pr_board.board([10758], query=limited, cache=cache)
        assert s["ready"] is False
        out = pr_board.todo([s])
        assert "Review #10758" not in out
        assert "#10758: could not read it again; the row is old" in out

    def test_a_transient_failure_with_no_cache_gives_an_error_row(
        self, tmp_path: Path
    ) -> None:
        def limited(_: str) -> dict[str, Any]:
            raise Transient("API rate limit exceeded")

        [s] = pr_board.board([10746], query=limited, cache=Cache(tmp_path))
        assert s == {
            "number": 10746,
            "url": "https://github.com/synnaxlabs/synnax/pull/10746",
            "error": "could not read: API rate limit exceeded",
        }

    def test_a_failed_cache_write_keeps_the_row_and_is_logged(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        class Full(Cache):
            def put(self, summary: dict[str, Any]) -> None:
                raise OSError(28, "No space left on device")

        rows = pr_board.board(
            [10746, 10731, 4335, 10758],
            query=FakeGitHub(recorded()),
            cache=Full(tmp_path),
            sleep=no_sleep,
        )
        assert [r["number"] for r in rows if "error" not in r] == [
            4335,
            10731,
            10746,
            10758,
        ]
        err = capsys.readouterr().err
        assert "could not cache #4335: [Errno 28] No space left on device" in err

    def test_more_prs_than_one_batch_keep_every_row(self, tmp_path: Path) -> None:
        template = recorded()[0]["repository"]["p10758"]
        _rollup(template)["pageInfo"]["hasNextPage"] = False
        template["mergeable"] = "MERGEABLE"
        numbers = list(range(1, 2 * pr_board.BATCH + 4))
        failing = pr_board.BATCH + 1  # in the second batch
        absent = 2 * pr_board.BATCH + 2
        clock = Clock()
        cache = Cache(tmp_path, clock=clock)
        url = f"https://github.com/synnaxlabs/synnax/pull/{failing + 1}"
        cache.put({**pr_board.summarize(template), "number": failing + 1, "url": url})
        clock.now += pr_board.MAX_AGE + 1

        def query(q: str) -> dict[str, Any]:
            asked = [int(a[1:]) for a in ALIAS.findall(q)]
            if failing in asked:
                raise Transient("HTTP 502")
            repo = {
                f"p{n}": None
                if n == absent
                else {
                    **copy.deepcopy(template),
                    "number": n,
                    "url": f"{pr_board.URL}{n}",
                }
                for n in asked
            }
            return {"repository": repo}

        rows = pr_board.board(numbers, query=query, cache=cache)
        assert [s["number"] for s in rows] == numbers
        assert rows[failing - 1]["error"] == "could not read: HTTP 502"
        assert rows[failing]["stale"] is True
        assert rows[absent - 1]["error"] == "no such pull request"
        assert all("error" not in s for s in rows[: pr_board.BATCH])
        assert all("error" not in s for s in rows[2 * pr_board.BATCH :][:1])
        text = pr_board.render_text(rows)
        assert f"#{failing}: could not read: HTTP 502" in text
        assert all(f"pull/{n} " in text for n in numbers)

    def test_a_cache_entry_of_another_version_is_ignored(self, tmp_path: Path) -> None:
        cache = Cache(tmp_path)
        cache.put({"number": 1})
        entry = json.loads((tmp_path / "pr" / "1.json").read_text())
        entry["version"] = pr_board.VERSION + 1
        (tmp_path / "pr" / "1.json").write_text(json.dumps(entry))
        assert cache.get(1, pr_board.MAX_AGE) is None


class TestBackoff:
    """Tests for retrying a query that GitHub refused for a while."""

    def test_it_waits_and_retries_until_the_query_passes(self) -> None:
        calls: list[str] = []
        waits: list[float] = []

        def flaky(q: str) -> dict[str, Any]:
            calls.append(q)
            if len(calls) < 3:
                raise Transient("HTTP 502")
            return {"ok": True}

        run = pr_board.with_backoff(flaky, sleep=waits.append, delays=(1.0, 2.0))
        assert run("q") == {"ok": True}
        assert waits == [1.0, 2.0]

    def test_it_raises_when_every_retry_fails(self) -> None:
        def down(_: str) -> dict[str, Any]:
            raise Transient("HTTP 504")

        run = pr_board.with_backoff(down, sleep=no_sleep, delays=(1.0,))
        with pytest.raises(Transient):
            run("q")

    def test_after_one_call_runs_out_of_retries_later_calls_fail_at_once(
        self,
    ) -> None:
        calls: list[str] = []
        waits: list[float] = []

        def limited(q: str) -> dict[str, Any]:
            calls.append(q)
            raise RateLimited("API rate limit exceeded")

        run = pr_board.with_backoff(limited, sleep=waits.append, delays=(1.0, 2.0))
        with pytest.raises(Transient):
            run("batch 1")
        with pytest.raises(Transient):
            run("batch 2")
        assert calls == ["batch 1"] * 3
        assert waits == [1.0, 2.0]

    def test_a_board_in_a_rate_limit_waits_once(self, tmp_path: Path) -> None:
        waits: list[float] = []

        def limited(_: str) -> dict[str, Any]:
            raise RateLimited("API rate limit exceeded")

        run = pr_board.with_backoff(limited, sleep=waits.append, delays=(1.0,))
        numbers = list(range(1, 3 * pr_board.BATCH + 1))
        rows = pr_board.board(numbers, query=run, cache=Cache(tmp_path))
        assert len(rows) == len(numbers)
        assert waits == [1.0]

    def test_one_retry_covers_a_short_network_failure(self) -> None:
        calls: list[str] = []
        waits: list[float] = []

        def waking(q: str) -> dict[str, Any]:
            calls.append(q)
            if len(calls) == 1:
                raise Unreachable("connection reset by peer")
            return {"ok": True}

        run = pr_board.with_backoff(waking, sleep=waits.append, delays=(1.0, 2.0))
        assert run("q") == {"ok": True}
        assert waits == [1.0]

    def test_a_network_outage_fails_after_one_retry_and_then_at_once(self) -> None:
        calls: list[str] = []
        waits: list[float] = []

        def down(q: str) -> dict[str, Any]:
            calls.append(q)
            raise Unreachable("connection reset by peer")

        run = pr_board.with_backoff(down, sleep=waits.append, delays=(1.0, 2.0))
        with pytest.raises(Unreachable):
            run("batch 1")
        with pytest.raises(Unreachable):
            run("batch 2")
        assert calls == ["batch 1"] * 2
        assert waits == [1.0]

    def test_a_server_error_fails_only_its_own_call(self) -> None:
        calls: list[str] = []

        def flaky(q: str) -> dict[str, Any]:
            calls.append(q)
            if q == "batch 1":
                raise Transient("HTTP 502")
            return {"ok": True}

        run = pr_board.with_backoff(flaky, sleep=no_sleep, delays=(1.0,))
        with pytest.raises(Transient):
            run("batch 1")
        assert run("batch 2") == {"ok": True}
        assert calls == ["batch 1", "batch 1", "batch 2"]


class TestSearchMine:
    """Tests for listing every open pull request of the login."""

    def test_it_pages_the_search_to_its_end(self) -> None:
        gh = FakeGitHub([])
        gh.searches.extend(
            [
                {
                    "pageInfo": {"hasNextPage": True, "endCursor": "c1"},
                    "nodes": [{"number": 3}, {"number": 1}],
                },
                {
                    "pageInfo": {"hasNextPage": False, "endCursor": "c2"},
                    "nodes": [{"number": 2}, {}],
                },
            ]
        )
        assert pr_board.search_mine(gh) == [1, 2, 3]
        assert 'after:"c1"' in gh.queries[1]


class TestRender:
    """Tests for the text and Markdown boards."""

    def summaries(self) -> list[dict[str, Any]]:
        return [pr_board.summarize(pr) for pr in raw().values()]

    def test_the_text_board_fits_100_columns_and_links_each_pull_request(
        self,
    ) -> None:
        text = pr_board.render_text(self.summaries())
        assert all(len(line) <= 100 for line in text.splitlines())
        for n in (10746, 10731, 4335, 10758):
            assert f"https://github.com/synnaxlabs/synnax/pull/{n}" in text

    def test_the_markdown_board_uses_short_links(self) -> None:
        md = pr_board.render_markdown(self.summaries())
        assert "[#4335](https://github.com/synnaxlabs/synnax/pull/4335)" in md
        assert "| queued 15 |" in md

    def test_the_todo_list_asks_the_user_only_for_ready_human_reviews(self) -> None:
        summaries = self.summaries()
        for s in summaries:
            if s["number"] == 10758:
                s["queued"] = False
                s["queue"] = None
        out = pr_board.todo(summaries)
        assert "For you:\n- Review #10758\n" in out
        assert "- #10731: Sedosaur 4/5, 5 open threads" in out
        assert "- #4335: conflicts" in out

    def test_the_todo_list_leaves_out_a_pull_request_that_only_waits(self) -> None:
        s = pr_board.summarize(raw()[10731])
        s["blockers"] = ["CI running", "Sedosaur pending"]
        assert "#10731" not in pr_board.todo([s])


class TestGhQuery:
    """Tests for running one query through a fake `gh`."""

    @pytest.fixture
    def gh(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> FakeGH:
        fake = FakeGH(tmp_path)
        monkeypatch.setenv("PATH", f"{fake.bin_dir}:{os.environ['PATH']}")
        return fake

    def test_it_returns_the_data(self, gh: FakeGH) -> None:
        gh.serve("api graphql", {"data": {"rateLimit": {"cost": 1}}})
        assert pr_board.gh_query("{rateLimit{cost}}") == {"rateLimit": {"cost": 1}}

    def test_a_server_error_is_transient(self, gh: FakeGH) -> None:
        gh.fail("api graphql", "gh: HTTP 504")
        with pytest.raises(Transient):
            pr_board.gh_query("{}")

    def test_a_reset_connection_is_unreachable(self, gh: FakeGH) -> None:
        gh.fail(
            "api graphql",
            'Post "https://api.github.com/graphql": read tcp 10.0.0.1:5->1.2.3.4:443: '
            "read: connection reset by peer",
        )
        with pytest.raises(Unreachable):
            pr_board.gh_query("{}")

    def test_a_rate_limit_is_rate_limited(self, gh: FakeGH) -> None:
        gh.fail("api graphql", "gh: API rate limit exceeded for user")
        with pytest.raises(RateLimited):
            pr_board.gh_query("{}")

    def test_a_server_error_is_not_a_rate_limit(self, gh: FakeGH) -> None:
        gh.fail("api graphql", "gh: HTTP 502")
        with pytest.raises(Transient) as e:
            pr_board.gh_query("{}")
        assert not isinstance(e.value, RateLimited)

    def test_a_missing_pull_request_is_not_an_error(self, gh: FakeGH) -> None:
        body = {
            "data": {"repository": {"p1": None}},
            "errors": [{"type": "NOT_FOUND", "message": "Could not resolve"}],
        }
        gh.serve("api graphql", body)
        assert pr_board.gh_query("{}") == {"repository": {"p1": None}}

    def test_a_body_that_names_a_rate_limit_is_data(self, gh: FakeGH) -> None:
        body = {"data": {"repository": {"p1": {"body": "On a rate limit, retry."}}}}
        gh.serve("api graphql", body)
        data = pr_board.gh_query("{}")
        assert data["repository"]["p1"]["body"] == "On a rate limit, retry."

    def test_a_hint_on_stderr_of_a_passed_call_is_ignored(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        gh = (
            "#!/bin/sh\n"
            "echo 'hint: rate limit? use gh event listen; HTTP 502 too' >&2\n"
            'echo \'{"data": {"ok": true}}\'\n'
        )
        bin_dir = write_stubs(tmp_path / "hint", {"gh": gh})
        monkeypatch.setenv("PATH", f"{bin_dir}:{os.environ['PATH']}")
        assert pr_board.gh_query("{}") == {"ok": True}

    def test_a_graphql_rate_limit_is_rate_limited(self, gh: FakeGH) -> None:
        gh.serve("api graphql", {"data": None, "errors": [{"type": "RATE_LIMITED"}]})
        with pytest.raises(RateLimited):
            pr_board.gh_query("{}")

    def test_any_other_error_raises(self, gh: FakeGH) -> None:
        gh.serve("api graphql", {"data": None, "errors": [{"type": "FORBIDDEN"}]})
        with pytest.raises(RuntimeError):
            pr_board.gh_query("{}")


class TestMain:
    """Tests for the command line."""

    @pytest.fixture(autouse=True)
    def cache(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        """Caches #10758 in a cache of its own."""
        monkeypatch.setenv("SYNNAX_AGENT_CACHE", str(tmp_path))
        Cache().put(pr_board.summarize(raw()[10758]))

    def test_it_prints_the_board_as_json(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        assert pr_board.main(["10758", "--format", "json"]) == 0
        [s] = json.loads(capsys.readouterr().out)
        assert s["ready"] is True

    def test_it_prints_the_markdown_board(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        pr_board.main(["10758", "--format", "markdown"])
        assert "[#10758]" in capsys.readouterr().out

    def test_a_failed_search_still_prints_the_given_pull_requests(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        def down(_: Any) -> list[int]:
            raise Transient("API rate limit exceeded")

        monkeypatch.setattr(pr_board, "search_mine", down)
        assert pr_board.main(["10758", "--mine", "--format", "json"]) == 0
        out = capsys.readouterr()
        assert json.loads(out.out)[0]["number"] == 10758
        assert "--mine: the search failed" in out.err

    def test_it_needs_a_pull_request(self) -> None:
        with pytest.raises(SystemExit):
            pr_board.main([])

    def test_it_reads_the_prs_of_a_fleet(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        (tmp_path / "fleet").mkdir()
        (tmp_path / "fleet" / "s1.json").write_text('{"prs": [10758]}')
        pr_board.main(["--fleet", "s1", "--format", "json"])
        assert json.loads(capsys.readouterr().out)[0]["number"] == 10758

    def test_a_missing_fleet_fails(self) -> None:
        with pytest.raises(SystemExit):
            pr_board.main(["--fleet", "nope"])
