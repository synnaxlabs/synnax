#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any

from login_check import JOB, STEP, check, last_kind, recovers
from logins import MAX_HOLDERS, Login

# 2027-01-15 08:00 UTC.
NOW = 1_800_000_000
HOUR = 3600
YEAR = 365 * 24 * HOUR
RESET = NOW + HOUR


def login(name: str, **fields: Any) -> Login:
    return Login(**{"name": name, "arn": "a", "agent": "claude"} | fields)


def logins(*found: Login) -> dict[str, Login]:
    return {login.name: login for login in found}


def seat(name: str, *, pool: str, agent: str = "claude") -> dict:
    tags = {"project": "synnax-agents", "seat": name, "agent": agent, "pool": pool}
    return {"state": "stopped", "tags": tags}


SEATS = {"i-1": seat("review-1", pool="review"), "i-2": seat("claude-1", pool="agent")}


class TestRecovers:
    """Tests for when a seat of an agent can next start on one of its logins."""

    def test_should_be_now_when_a_login_is_usable(self) -> None:
        found = logins(login("claude-1", expires=NOW + YEAR))
        assert recovers(found, agent="claude", now=NOW) == NOW

    def test_should_be_the_earliest_reset_when_every_login_is_limited(self) -> None:
        found = logins(
            login("claude-1", expires=NOW + YEAR, limited_until=NOW + 3 * HOUR),
            login("claude-2", expires=NOW + YEAR, limited_until=RESET),
        )
        assert recovers(found, agent="claude", now=NOW) == RESET

    def test_should_skip_a_reset_after_the_login_expires(self) -> None:
        found = logins(
            login("claude-1", expires=RESET, limited_until=RESET),
            login("claude-2", expires=NOW + YEAR, limited_until=NOW + 2 * HOUR),
        )
        assert recovers(found, agent="claude", now=NOW) == NOW + 2 * HOUR

    def test_should_be_none_when_every_login_is_expired_or_broken(self) -> None:
        found = logins(
            login("claude-1", expires=NOW),
            login("claude-2", expires=NOW + YEAR, broken=True),
        )
        assert recovers(found, agent="claude", now=NOW) is None

    def test_should_be_none_when_only_another_agent_has_a_login(self) -> None:
        found = logins(login("codex-1", agent="codex", expires=NOW + YEAR))
        assert recovers(found, agent="claude", now=NOW) is None

    def test_should_count_a_login_with_the_most_holders_as_usable(self) -> None:
        full = login("claude-1", expires=NOW + YEAR, holders=["h"] * MAX_HOLDERS)
        assert recovers(logins(full), agent="claude", now=NOW) == NOW


class TestCheck:
    """Tests for the alert when no login can start a seat."""

    def test_should_pass_when_one_login_is_usable(self) -> None:
        found = logins(
            login("claude-1", expires=NOW + YEAR, limited_until=RESET),
            login("claude-2", expires=NOW + YEAR),
        )
        assert check(found, seats=SEATS, now=NOW) == (True, ["claude logins: usable"])

    def test_should_fail_with_the_earliest_reset_when_all_are_limited(self) -> None:
        found = logins(
            login("claude-1", expires=NOW + YEAR, limited_until=NOW + 3 * HOUR),
            login("claude-2", expires=NOW + YEAR, limited_until=RESET),
        )
        assert check(found, seats=SEATS, now=NOW) == (
            False,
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
        passed, lines = check(found, seats=SEATS, now=NOW)
        assert not passed
        assert lines[0].endswith("resets 2027-01-15 09:00 UTC")

    def test_should_pass_and_ask_for_a_token_when_no_login_is_stored(self) -> None:
        assert check({}, seats=SEATS, now=NOW) == (
            True,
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
        assert check({}, seats={}, now=NOW) == (True, [])

    def test_should_pass_when_every_login_is_expired_or_broken(self) -> None:
        found = logins(
            login("claude-1", expires=NOW),
            login("claude-2", expires=NOW + YEAR, broken=True),
        )
        passed, _ = check(found, seats=SEATS, now=NOW)
        assert passed


def api(*runs: list[dict]) -> dict[str, dict]:
    """The API bodies of scheduled runs, newest first, each with the given jobs."""
    ids = list(range(len(runs), 0, -1))
    bodies = {
        "/repos/synnaxlabs/synnax/actions/workflows/check.runners.yaml/runs"
        "?event=schedule&status=completed&per_page=5": {
            "workflow_runs": [{"id": i} for i in ids]
        }
    }
    for i, jobs in zip(ids, runs, strict=True):
        bodies[f"/repos/synnaxlabs/synnax/actions/runs/{i}/jobs"] = {"jobs": jobs}
    return bodies


def usage(conclusion: str, outage: str = "skipped") -> dict:
    """A usage check job with the given conclusion and outage step conclusion."""
    steps = [{"name": STEP, "conclusion": outage}]
    return {"name": JOB, "conclusion": conclusion, "steps": steps}


OUTAGE_RUN = [usage("failure", outage="failure")]
# A run that could not read the logins, so the outage step was skipped.
ERROR_RUN = [usage("failure")]
PASSED_RUN = [usage("success")]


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
