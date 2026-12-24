#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest

from login_check import (
    FEW,
    JOB,
    LOW,
    LOW_STEP,
    OUTAGE,
    STEP,
    check,
    last_kind,
    starts,
    warned,
)
from logins import MAX_HOLDERS, Login

# 2027-01-15 08:00 UTC.
NOW = 1_800_000_000
HOUR = 3600
YEAR = 365 * 24 * HOUR
RESET = NOW + HOUR


def login(
    name: str,
    *,
    agent: str = "claude",
    expires: int,
    limited_until: int = 0,
    broken: bool = False,
    holders: list[str] | None = None,
) -> Login:
    return Login(
        name=name,
        arn="a",
        agent=agent,
        expires=expires,
        limited_until=limited_until,
        broken=broken,
        holders=holders or [],
    )


def logins(*found: Login) -> dict[str, Login]:
    return {login.name: login for login in found}


def seat(name: str, *, pool: str, agent: str = "claude") -> dict:
    tags = {"project": "synnax-agents", "seat": name, "agent": agent, "pool": pool}
    return {"state": "stopped", "tags": tags}


SEATS = {"i-1": seat("review-1", pool="review"), "i-2": seat("claude-1", pool="agent")}


class TestStarts:
    """Tests for when a seat of an agent can next start on each of its logins."""

    def test_should_be_now_when_a_login_is_usable(self) -> None:
        found = logins(login("claude-1", expires=NOW + YEAR))
        assert starts(found, agent="claude", now=NOW) == [NOW]

    def test_should_be_each_reset_earliest_first_when_every_login_is_limited(
        self,
    ) -> None:
        found = logins(
            login("claude-1", expires=NOW + YEAR, limited_until=NOW + 3 * HOUR),
            login("claude-2", expires=NOW + YEAR, limited_until=RESET),
        )
        assert starts(found, agent="claude", now=NOW) == [RESET, NOW + 3 * HOUR]

    def test_should_skip_a_reset_after_the_login_expires(self) -> None:
        found = logins(
            login("claude-1", expires=RESET, limited_until=RESET),
            login("claude-2", expires=NOW + YEAR, limited_until=NOW + 2 * HOUR),
        )
        assert starts(found, agent="claude", now=NOW) == [NOW + 2 * HOUR]

    def test_should_be_empty_when_every_login_is_expired_or_broken(self) -> None:
        found = logins(
            login("claude-1", expires=NOW),
            login("claude-2", expires=NOW + YEAR, broken=True),
        )
        assert starts(found, agent="claude", now=NOW) == []

    def test_should_be_empty_when_only_another_agent_has_a_login(self) -> None:
        found = logins(login("codex-1", agent="codex", expires=NOW + YEAR))
        assert starts(found, agent="claude", now=NOW) == []

    def test_should_count_a_login_with_the_most_holders_as_usable(self) -> None:
        full = login("claude-1", expires=NOW + YEAR, holders=["h"] * MAX_HOLDERS)
        assert starts(logins(full), agent="claude", now=NOW) == [NOW]


class TestCheck:
    """Tests for the alert when no login can start a seat."""

    def test_should_pass_when_more_than_a_few_logins_are_usable(self) -> None:
        free = [login(f"claude-{i}", expires=NOW + YEAR) for i in range(FEW + 1)]
        limited = login("limited", expires=NOW + YEAR, limited_until=RESET)
        found = logins(*free, limited)
        assert check(found, seats=SEATS, now=NOW) == (0, ["claude logins: usable"])

    def test_should_warn_when_limits_leave_a_few_logins_usable(self) -> None:
        free = [login(f"claude-{i}", expires=NOW + YEAR) for i in range(FEW)]
        found = logins(
            *free,
            login("limited-1", expires=NOW + YEAR, limited_until=NOW + 3 * HOUR),
            login("limited-2", expires=NOW + YEAR, limited_until=RESET),
            login("broken", expires=NOW + YEAR, broken=True),
        )
        assert check(found, seats=SEATS, now=NOW) == (
            LOW,
            [
                "claude logins: only 2 of 4 usable. The next usage limit resets"
                " 2027-01-15 09:00 UTC"
            ],
        )

    def test_should_pass_when_no_login_is_at_a_limit(self) -> None:
        found = logins(login("claude-1", expires=NOW + YEAR))
        assert check(found, seats=SEATS, now=NOW) == (0, ["claude logins: usable"])

    def test_should_fail_with_the_earliest_reset_when_all_are_limited(self) -> None:
        found = logins(
            login("claude-1", expires=NOW + YEAR, limited_until=NOW + 3 * HOUR),
            login("claude-2", expires=NOW + YEAR, limited_until=RESET),
        )
        assert check(found, seats=SEATS, now=NOW) == (
            OUTAGE,
            [
                "claude logins: none usable, so agent and review seats stay stopped."
                " The first usage limit resets 2027-01-15 09:00 UTC"
            ],
        )

    def test_should_count_an_expired_login_as_unusable(self) -> None:
        found = logins(
            login("claude-1", expires=NOW),
            login("claude-2", expires=NOW + YEAR, limited_until=RESET),
        )
        code, lines = check(found, seats=SEATS, now=NOW)
        assert code == OUTAGE
        assert lines[0].endswith("resets 2027-01-15 09:00 UTC")

    def test_should_pass_and_ask_for_a_token_when_no_login_is_stored(self) -> None:
        assert check({}, seats=SEATS, now=NOW) == (
            0,
            [
                "claude logins: none usable, so agent and review seats stay stopped."
                " Each is expired or broken, or none is stored: store a new token"
            ],
        )

    def test_should_name_only_the_pools_of_the_blocked_agent(self) -> None:
        seats = {"i-1": seat("review-1", pool="review")} | {
            "i-3": seat("codex-1", pool="agent", agent="codex")
        }
        _, lines = check({}, seats=seats, now=NOW)
        assert lines[0].startswith("claude logins: none usable, so review seats ")

    def test_should_pass_with_no_seat_of_a_shared_agent(self) -> None:
        assert check({}, seats={}, now=NOW) == (0, [])

    def test_should_pass_when_every_login_is_expired_or_broken(self) -> None:
        found = logins(
            login("claude-1", expires=NOW),
            login("claude-2", expires=NOW + YEAR, broken=True),
        )
        code, _ = check(found, seats=SEATS, now=NOW)
        assert code == 0


def api(*runs: list[dict], count: int = 5) -> dict[str, dict]:
    """The API bodies of the last count scheduled runs, newest first, each with the
    given jobs."""
    ids = list(range(len(runs), 0, -1))
    bodies = {
        "/repos/synnaxlabs/synnax/actions/workflows/check.runners.yaml/runs"
        f"?event=schedule&status=completed&per_page={count}": {
            "workflow_runs": [{"id": i} for i in ids]
        }
    }
    for i, jobs in zip(ids, runs, strict=True):
        bodies[f"/repos/synnaxlabs/synnax/actions/runs/{i}/jobs"] = {"jobs": jobs}
    return bodies


def usage(conclusion: str, outage: str = "skipped", low: str = "skipped") -> dict:
    """A usage check job with the given conclusion and step conclusions."""
    steps = [
        {"name": STEP, "conclusion": outage},
        {"name": LOW_STEP, "conclusion": low},
    ]
    return {"name": JOB, "conclusion": conclusion, "steps": steps}


OUTAGE_RUN = [usage("failure", outage="failure")]
# A run that could not read the logins, so the outage step was skipped.
ERROR_RUN = [usage("failure")]
PASSED_RUN = [usage("success")]
LOW_RUN = [usage("success", low="success")]
# A run that could not post the warning to Slack.
UNPOSTED_RUN = [usage("failure", low="success")]


def posts(now: str, *runs: list[dict]) -> bool:
    """Whether a check that ends as now posts after runs, newest first."""
    return last_kind(api(*runs).__getitem__) != now


class TestLastKind:
    """Tests for the kind of the last usage check, so each kind of failure posts
    once."""

    def test_should_not_post_an_outage_after_an_outage(self) -> None:
        assert not posts("outage", OUTAGE_RUN, PASSED_RUN)

    def test_should_not_post_an_error_after_an_error(self) -> None:
        assert not posts("error", ERROR_RUN, PASSED_RUN)

    def test_should_post_an_outage_after_an_error(self) -> None:
        assert posts("outage", ERROR_RUN, OUTAGE_RUN)

    def test_should_post_an_error_after_an_outage(self) -> None:
        assert posts("error", OUTAGE_RUN, ERROR_RUN)

    def test_should_post_an_outage_after_a_passed_check(self) -> None:
        assert posts("outage", PASSED_RUN, OUTAGE_RUN)

    def test_should_post_an_outage_after_a_low_check(self) -> None:
        assert posts("outage", LOW_RUN)

    def test_should_post_an_error_after_a_warning_that_did_not_post(self) -> None:
        assert posts("error", UNPOSTED_RUN, ERROR_RUN)

    def test_should_look_past_a_run_that_skipped_the_check(self) -> None:
        daily = [
            usage("skipped"),
            {"name": "Check the Claude logins", "conclusion": "failure", "steps": []},
        ]
        assert last_kind(api(daily, OUTAGE_RUN).__getitem__) == "outage"

    def test_should_look_past_a_cancelled_check(self) -> None:
        assert last_kind(api([usage("cancelled")], ERROR_RUN).__getitem__) == "error"

    def test_should_be_none_with_no_finished_check(self) -> None:
        assert last_kind(api().__getitem__) == "none"


class TestWarned:
    """Tests for whether a check of the last day already warned."""

    @pytest.mark.parametrize(
        ("runs", "expected"),
        [
            ([], False),
            ([PASSED_RUN, ERROR_RUN], False),
            ([LOW_RUN], True),
            ([PASSED_RUN, ERROR_RUN, PASSED_RUN, LOW_RUN], True),
            ([OUTAGE_RUN, PASSED_RUN], True),
            ([UNPOSTED_RUN, PASSED_RUN], False),
            ([UNPOSTED_RUN, PASSED_RUN, LOW_RUN], True),
        ],
    )
    def test_should_find_a_low_check_that_posted_or_an_outage(
        self, runs: list[list[dict]], expected: bool
    ) -> None:
        assert warned(api(*runs, count=25).__getitem__) == expected
