#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from datetime import UTC, datetime, timedelta
from typing import Any

import pytest

from failure_streak import Run, decide, message, parse

URL = "https://github.com/o/r/actions/runs/9"
START = datetime(2026, 12, 10, tzinfo=UTC)
FAILED = f"Scheduled run of Relay - Queue ended in failure: {URL}"


def runs(conclusions: str, every: timedelta = timedelta(minutes=10)) -> list[Run]:
    """Returns one run per letter, oldest first: F failed, T timed out, P passed, and
    C cancelled."""
    names = {"F": "failure", "T": "timed_out", "P": "success", "C": "cancelled"}
    return [Run(START + i * every, names[c]) for i, c in enumerate(conclusions)]


def last(conclusions: str, every: timedelta = timedelta(minutes=10)) -> str:
    return decide("Relay - Queue", URL, runs(conclusions, every))


class TestDecide:
    """Tests the message for the last of a series of scheduled runs."""

    def test_the_first_failure_after_a_pass_posts(self) -> None:
        assert last("PPF") == FAILED

    def test_a_timeout_posts_with_its_conclusion(self) -> None:
        assert last("PT") == f"Scheduled run of Relay - Queue ended in timed_out: {URL}"

    def test_a_failure_with_no_history_posts(self) -> None:
        assert last("F") == FAILED

    def test_later_failures_of_a_streak_stay_silent(self) -> None:
        assert last("PFF") == ""
        assert last("PF" + "F" * 50) == ""

    def test_a_streak_of_a_day_posts_once(self) -> None:
        series = runs("P" + "F" * 144)
        posts = [decide("Relay - Queue", URL, series[: i + 1]) for i in range(145)]
        assert [p for p in posts if p] == [FAILED]

    def test_the_first_pass_after_a_streak_posts_the_count(self) -> None:
        want = f"Relay - Queue passes again after 6 failed runs: {URL}"
        assert last("PFFFFFFP") == want

    def test_one_failed_run_is_singular(self) -> None:
        want = f"Relay - Queue passes again after 1 failed run: {URL}"
        assert last("PFP") == want

    def test_a_second_pass_stays_silent(self) -> None:
        assert last("PFPP") == ""

    def test_passes_with_no_failure_stay_silent(self) -> None:
        assert last("PPP") == ""

    def test_a_cancelled_run_does_not_end_a_streak(self) -> None:
        assert last("PFCF") == ""
        assert last("PFCP") == (f"Relay - Queue passes again after 1 failed run: {URL}")

    def test_a_cancelled_run_does_not_post(self) -> None:
        assert last("PFC") == ""

    def test_a_flapping_workflow_posts_two_times_in_the_quiet_time(self) -> None:
        series = runs("PF" * 18)  # Six hours of runs each 10 minutes.
        posts = [decide("Relay - Queue", URL, series[: i + 1]) for i in range(36)]
        assert [p for p in posts if p] == [
            FAILED,
            f"Relay - Queue passes again after 1 failed run: {URL}",
        ]

    def test_a_flapping_workflow_posts_again_after_the_quiet_time(self) -> None:
        series = runs("PF" * 40)
        posts = [decide("Relay - Queue", URL, series[: i + 1]) for i in range(80)]
        minutes = [10 * i for i, p in enumerate(posts) if p]
        # Each failure that posts comes six hours after the pass that posted.
        assert minutes == [10, 20, 390, 400, 770, 780]

    def test_a_streak_that_starts_in_the_quiet_time_posts_when_it_ends(self) -> None:
        # A short failure posts, then a long streak starts 20 minutes later.
        series = runs("PFP" + "F" * 40)
        posts = [decide("Relay - Queue", URL, series[: i + 1]) for i in range(43)]
        failures = [i for i, p in enumerate(posts) if p == FAILED]
        assert failures[0] == 1
        # The pass at 20 minutes posts, so the streak posts six hours after it.
        assert series[failures[1]].created - series[2].created == timedelta(hours=6)

    def test_a_daily_workflow_posts_each_failure(self) -> None:
        day = timedelta(days=1)
        assert last("PF", day) == FAILED
        assert last("PFF", day) == FAILED
        assert last("PFFF", day) == FAILED

    def test_a_daily_workflow_posts_when_it_passes_again(self) -> None:
        want = f"Relay - Queue passes again after 3 failed runs: {URL}"
        assert last("PFFFP", timedelta(days=1)) == want


class FakeApi:
    """Answers the run listing with runs, newest first, and records each call."""

    def __init__(self, conclusions: list[str]) -> None:
        self.conclusions = conclusions
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args)
        listed = [
            {
                "created_at": (START + i * timedelta(minutes=10)).isoformat(),
                "conclusion": c,
            }
            for i, c in enumerate(self.conclusions)
        ]
        return json.dumps({"workflow_runs": listed[::-1]})


def current(conclusion: str, minutes: int) -> dict[str, Any]:
    created = START + timedelta(minutes=minutes)
    return {
        "name": "Relay - Queue",
        "html_url": URL,
        "workflow_id": 42,
        "head_branch": "main",
        "created_at": created.isoformat().replace("+00:00", "Z"),
        "conclusion": conclusion,
    }


class TestMessage:
    """Tests reading the earlier runs through the API."""

    def test_it_lists_earlier_scheduled_runs_of_the_branch(self) -> None:
        api = FakeApi(["success"])
        message(api, "o/r", current("failure", 10))
        [call] = api.calls
        assert call[0] == "repos/o/r/actions/workflows/42/runs"
        assert "event=schedule" in call
        assert "branch=main" in call
        assert "created=<2026-12-10T00:10:00Z" in call
        assert "per_page=100" in call

    def test_it_sorts_the_listing_oldest_first(self) -> None:
        api = FakeApi(["success", "failure", "failure"])
        want = f"Relay - Queue passes again after 2 failed runs: {URL}"
        assert message(api, "o/r", current("success", 30)) == want

    def test_a_failure_after_a_pass_posts(self) -> None:
        assert message(FakeApi(["success"]), "o/r", current("failure", 10)) == FAILED

    def test_a_failure_in_a_streak_stays_silent(self) -> None:
        api = FakeApi(["success", "failure"])
        assert message(api, "o/r", current("failure", 20)) == ""

    def test_a_run_still_in_progress_counts_as_neither(self) -> None:
        run = parse({"created_at": "2026-12-10T00:00:00Z", "conclusion": None})
        assert run == Run(START, "")


@pytest.mark.parametrize("conclusion", ["skipped", "neutral", "action_required"])
def test_other_conclusions_do_not_post(conclusion: str) -> None:
    assert decide("X", URL, [Run(START, conclusion)]) == ""
