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
from datetime import UTC, datetime, timedelta
from typing import Any

import pytest

import triage_failures
from failure_streak import (
    DIGESTED,
    PAGE,
    PAGES,
    Run,
    decide,
    enough,
    message,
    parse,
    post,
)

URL = "https://github.com/o/r/actions/runs/9"
# The start of a window, so the window of a run is its minutes over 360.
START = datetime(2026, 12, 10, tzinfo=UTC)
TEN = timedelta(minutes=10)
FAILED = f"Scheduled run of Relay - Queue ended in failure: {URL}"
LETTERS = {"F": "failure", "T": "timed_out", "P": "success", "C": "cancelled"}


def passes(n: int, noun: str = "runs") -> str:
    return f"Relay - Queue passes again after {n} failed {noun}: {URL}"


def runs(conclusions: str, every: timedelta = TEN) -> list[Run]:
    """Returns one run per letter, oldest first: F failed, T timed out, P passed, and
    C cancelled."""
    return [Run(START + i * every, LETTERS[c]) for i, c in enumerate(conclusions)]


def last(conclusions: str, every: timedelta = TEN) -> str:
    return decide("Relay - Queue", URL, runs(conclusions, every))


def posts(series: list[Run]) -> list[tuple[int, str]]:
    """Returns the index and the message of each run of series that posts."""
    out = [
        (i, decide("Relay - Queue", URL, series[: i + 1])) for i in range(len(series))
    ]
    return [(i, m) for i, m in out if m]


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

    def test_a_streak_of_a_week_posts_once(self) -> None:
        assert posts(runs("P" + "F" * 1008)) == [(1, FAILED)]

    def test_the_first_pass_after_a_streak_posts_the_count(self) -> None:
        assert last("PFFFFFFP") == passes(6)

    def test_one_failed_run_is_singular(self) -> None:
        assert last("PFP") == passes(1, "run")

    def test_a_second_pass_stays_silent(self) -> None:
        assert last("PFPP") == ""

    def test_passes_with_no_failure_stay_silent(self) -> None:
        assert last("PPP") == ""

    def test_a_cancelled_run_does_not_end_a_streak(self) -> None:
        assert last("PFCF") == ""
        assert last("PFCP") == passes(1, "run")

    def test_a_cancelled_run_does_not_post(self) -> None:
        assert last("PFC") == ""

    def test_a_flapping_workflow_posts_two_times_in_a_window(self) -> None:
        # Six hours of runs each 10 minutes.
        assert posts(runs("PF" * 18)) == [(1, FAILED), (2, passes(1, "run"))]

    def test_a_flapping_workflow_never_goes_silent(self) -> None:
        # Five days, past any one page of history.
        found = [i for i, _ in posts(runs("PF" * 360))]
        assert found == [i for w in range(20) for i in (36 * w + 1, 36 * w + 2)]

    def test_a_streak_after_a_short_failure_posts_in_the_next_window(self) -> None:
        series = runs("PFP" + "F" * 40)
        assert posts(series) == [(1, FAILED), (2, passes(1, "run")), (36, FAILED)]
        assert series[36].created == START + timedelta(hours=6)

    def test_a_streak_that_posts_late_posts_its_recovery(self) -> None:
        assert last("PFP" + "F" * 40 + "P") == passes(40)

    def test_a_streak_that_never_posts_does_not_post_its_recovery(self) -> None:
        assert last("PFPFFP") == ""

    def test_a_daily_workflow_posts_each_failure(self) -> None:
        day = timedelta(days=1)
        assert last("PF", day) == FAILED
        assert last("PFF", day) == FAILED
        assert last("PFFF", day) == FAILED

    def test_a_daily_workflow_posts_when_it_passes_again(self) -> None:
        assert last("PFFFP", timedelta(days=1)) == passes(3)

    def test_a_count_without_its_start_is_a_floor(self) -> None:
        series = runs("FFFFFP")
        assert decide("Relay - Queue", URL, series, complete=False) == (
            f"Relay - Queue passes again after at least 5 failed runs: {URL}"
        )

    @pytest.mark.parametrize("conclusion", ["skipped", "neutral", "action_required"])
    def test_other_conclusions_do_not_post(self, conclusion: str) -> None:
        assert decide("X", URL, [Run(START, conclusion)]) == ""

    @pytest.mark.parametrize(
        "pattern", ["PF", "PFF", "PFFFFFFFFP", "PFPPFFP", "FFFFFFFFFFFFFFFFFFFFFFFFFP"]
    )
    def test_a_decision_does_not_depend_on_how_far_back_it_reads(
        self, pattern: str
    ) -> None:
        series = runs(pattern * 60)
        for i in range(0, len(series), 7):
            whole = decide("Relay - Queue", URL, series[: i + 1])
            for k in range(i, -1, -1):
                if enough(series[k : i + 1]):
                    assert decide("Relay - Queue", URL, series[k : i + 1]) == whole
                    break


def stamp(t: datetime) -> str:
    return t.isoformat().replace("+00:00", "Z")


def created(call: tuple[str, ...]) -> str:
    return next(a for a in call if a.startswith("created="))[len("created=") :]


class FakeApi:
    """Answers the run listings and the attempt reads from a series of runs, and
    records each call."""

    def __init__(self, series: list[Run], attempts: str = "") -> None:
        """attempts holds a letter for each earlier attempt of the run, first first."""
        self.series = series
        self.attempts = attempts
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args)
        if "/attempts/" in args[0]:
            n = int(args[0].rsplit("/", 1)[1])
            return json.dumps({"conclusion": LETTERS[self.attempts[n - 1]]})
        bound = created(args)
        page = int(next(a for a in args if a.startswith("page="))[5:])
        t = datetime.fromisoformat(bound[1:])
        if bound[0] == "<":
            match = [r for r in self.series if r.created < t]
        else:
            match = [r for r in self.series if r.created > t]
        match.sort(key=lambda r: r.created, reverse=True)
        listed = match[(page - 1) * PAGE : page * PAGE]
        out = [
            {"created_at": stamp(r.created), "conclusion": r.conclusion} for r in listed
        ]
        return json.dumps({"workflow_runs": out})


def attempt(conclusion: str, at: int, n: int = 1) -> dict[str, Any]:
    return {
        "id": 9,
        "run_attempt": n,
        "name": "Relay - Queue",
        "html_url": URL,
        "workflow_id": 42,
        "head_branch": "main",
        "created_at": stamp(START + at * TEN),
        "conclusion": conclusion,
    }


class TestMessage:
    """Tests reading the earlier runs and attempts through the API."""

    def test_it_lists_earlier_scheduled_runs_of_the_branch(self) -> None:
        api = FakeApi(runs("P"))
        message(api, "o/r", attempt("failure", 1))
        [call] = api.calls
        assert call[0] == "repos/o/r/actions/workflows/42/runs"
        assert "event=schedule" in call
        assert "branch=main" in call
        assert "created=<2026-12-10T00:10:00Z" in call
        assert f"per_page={PAGE}" in call

    def test_a_failure_after_a_pass_posts(self) -> None:
        assert message(FakeApi(runs("P")), "o/r", attempt("failure", 1)) == FAILED

    def test_a_failure_in_a_streak_stays_silent(self) -> None:
        assert message(FakeApi(runs("PF")), "o/r", attempt("failure", 2)) == ""

    def test_it_pages_back_to_the_last_pass(self) -> None:
        api = FakeApi(runs("P" + "F" * 250))
        assert message(api, "o/r", attempt("success", 251)) == passes(250)
        assert len(api.calls) == 3

    def test_it_stops_at_the_page_limit(self) -> None:
        n = PAGE * PAGES + 50
        api = FakeApi(runs("F" * n))
        want = f"Relay - Queue passes again after at least {PAGE * PAGES} failed runs"
        assert message(api, "o/r", attempt("success", n)).startswith(want)
        assert len(api.calls) == PAGES

    def test_a_run_still_in_progress_counts_as_neither(self) -> None:
        run = parse({"created_at": "2026-12-10T00:00:00Z", "conclusion": None})
        assert run == Run(START, "")


class TestRerun:
    """Tests a later attempt of a scheduled run."""

    def test_a_pass_after_a_failed_attempt_that_posted_posts(self) -> None:
        api = FakeApi(runs("P"), attempts="F")
        assert message(api, "o/r", attempt("success", 1, n=2)) == passes(1, "run")
        assert "repos/o/r/actions/runs/9/attempts/1" in [c[0] for c in api.calls]

    def test_a_pass_after_a_failed_attempt_that_did_not_post_stays_silent(
        self,
    ) -> None:
        api = FakeApi(runs("PFP"), attempts="F")
        assert message(api, "o/r", attempt("success", 3, n=2)) == ""

    def test_a_pass_counts_the_streak_before_the_failed_attempt(self) -> None:
        api = FakeApi(runs("PFF"), attempts="F")
        assert message(api, "o/r", attempt("success", 3, n=2)) == passes(3)

    def test_a_pass_after_a_passed_attempt_does_not_post_again(self) -> None:
        api = FakeApi(runs("PF"), attempts="P")
        assert message(api, "o/r", attempt("success", 2, n=2)) == ""

    def test_a_third_attempt_stops_at_the_second_when_it_decided(self) -> None:
        api = FakeApi(runs("PF"), attempts="FP")
        assert message(api, "o/r", attempt("success", 2, n=3)) == ""
        reads = [c[0] for c in api.calls if "/attempts/" in c[0]]
        assert reads == ["repos/o/r/actions/runs/9/attempts/2"]

    def test_a_cancelled_middle_attempt_does_not_hide_the_failed_one(self) -> None:
        api = FakeApi(runs("P"), attempts="FC")
        assert message(api, "o/r", attempt("success", 1, n=3)) == passes(1, "run")

    def test_several_cancelled_attempts_do_not_hide_the_failed_one(self) -> None:
        api = FakeApi(runs("P"), attempts="FCCC")
        assert message(api, "o/r", attempt("success", 1, n=5)) == passes(1, "run")
        reads = [c[0] for c in api.calls if "/attempts/" in c[0]]
        assert reads == [f"repos/o/r/actions/runs/9/attempts/{n}" for n in (4, 3, 2, 1)]

    def test_every_earlier_attempt_cancelled_decides_as_a_first_attempt(self) -> None:
        assert message(
            FakeApi(runs("PF"), attempts="CC"), "o/r", attempt("success", 2, n=3)
        ) == passes(1, "run")
        assert (
            message(
                FakeApi(runs("P"), attempts="CC"), "o/r", attempt("failure", 1, n=3)
            )
            == FAILED
        )

    def test_a_failure_after_a_failed_and_a_cancelled_attempt_stays_silent(
        self,
    ) -> None:
        api = FakeApi(runs("P"), attempts="FC")
        assert message(api, "o/r", attempt("failure", 1, n=3)) == ""

    def test_a_pass_after_a_passed_and_a_cancelled_attempt_stays_silent(
        self,
    ) -> None:
        api = FakeApi(runs("PF"), attempts="PC")
        assert message(api, "o/r", attempt("success", 2, n=3)) == ""

    def test_a_cancelled_attempt_reads_nothing(self) -> None:
        api = FakeApi(runs("PF"), attempts="F")
        assert message(api, "o/r", attempt("cancelled", 2, n=2)) == ""
        assert api.calls == []

    def test_a_pass_after_a_cancelled_attempt_decides_as_a_new_pass(self) -> None:
        api = FakeApi(runs("PF"), attempts="C")
        assert message(api, "o/r", attempt("success", 2, n=2)) == passes(1, "run")

    def test_a_failure_after_a_failed_attempt_does_not_post_again(self) -> None:
        api = FakeApi(runs("P"), attempts="F")
        assert message(api, "o/r", attempt("failure", 1, n=2)) == ""

    def test_a_failure_after_a_passed_attempt_decides_as_a_new_failure(self) -> None:
        api = FakeApi(runs("P"), attempts="P")
        assert message(api, "o/r", attempt("failure", 1, n=2)) == FAILED

    def test_a_rerun_with_a_newer_decided_run_stays_silent(self) -> None:
        api = FakeApi(runs("PFFP"), attempts="F")
        assert message(api, "o/r", attempt("success", 2, n=2)) == ""
        assert created(api.calls[0]) == ">2026-12-10T00:20:00Z"

    def test_a_newer_run_in_progress_does_not_stop_the_rerun(self) -> None:
        api = FakeApi([*runs("P"), Run(START + 2 * TEN, "")], attempts="F")
        assert message(api, "o/r", attempt("success", 1, n=2)) == passes(1, "run")


NIGHTLY = ".github/workflows/nightly.yaml"
INFRA = "##[error]The job has exceeded the maximum execution time of 1h0m0s"


class PostApi:
    """Answers the reads of one failed run with no earlier runs. jobs maps the name of
    each job to its conclusion. A call whose path holds a text of fail fails."""

    def __init__(
        self,
        jobs: dict[str, str],
        *,
        annotation: str = "",
        posted: dict[str, Any] | None = None,
        fail: tuple[str, ...] = (),
        run: dict[str, Any] | None = None,
    ) -> None:
        self.jobs = jobs
        self.annotation = annotation
        self.posted = posted
        self.fail = fail
        self.run = run
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args)
        path = args[0]
        if any(f in path for f in self.fail):
            raise subprocess.CalledProcessError(1, path)
        if "/workflows/42/" in path:
            return json.dumps({"workflow_runs": []})
        if "/workflows/report.ci-failures.yaml/" in path:
            return "5\n" if self.posted else ""
        if "/runs/5/jobs" in path:
            return "50\n"
        if "/check-runs/50/" in path:
            return json.dumps(self.posted)
        if "/runs/9/" in path:
            rows = [
                {
                    "id": i + 1,
                    "name": name,
                    "conclusion": conclusion,
                    "runner_id": 1,
                    "html_url": f"{URL}/job/{i + 1}",
                    "completed_at": "2026-12-10T01:00:00Z",
                    "run_attempt": 1,
                    "steps": [],
                }
                for i, (name, conclusion) in enumerate(self.jobs.items())
            ]
            return "\n".join(json.dumps(r) for r in rows)
        if path.endswith("/runs/9"):
            return json.dumps(self.run)
        if "/annotations" in path:
            return self.annotation
        return ""


def failed_run(path: str, hours: int = 1) -> dict[str, Any]:
    return {
        **attempt("failure", 0),
        "path": path,
        "event": "schedule",
        "status": "completed",
        "head_sha": "abc",
        "updated_at": stamp(START + timedelta(hours=hours)),
        "display_title": "Nightly",
    }


class TestPost:
    """Tests the text of a failure with its jobs, and what the digest lists."""

    RELAY = ".github/workflows/relay.queue.yaml"

    def text(self, api: PostApi, path: str, hours: int = 1) -> str:
        api.run = failed_run(path, hours)
        return post(api, "o/r", api.run)

    def test_a_failure_names_its_jobs(self) -> None:
        jobs = dict.fromkeys(["CI / OK", "a", "b", "c", "d"], "failure")
        assert self.text(PostApi(jobs), self.RELAY) == (
            f"{FAILED}\nFailed jobs: a, b, c, and 1 more."
        )

    def test_a_failure_posts_when_its_jobs_cannot_be_read(self) -> None:
        api = PostApi({"a": "failure"}, fail=("/attempts/",))
        assert self.text(api, self.RELAY) == FAILED

    def test_a_pass_names_no_job(self) -> None:
        api = FakeApi(runs("PF"))
        run = {**attempt("success", 2), "path": self.RELAY}
        assert post(api, "o/r", run) == passes(1, "run")

    def test_only_nightly_is_digested(self) -> None:
        assert {NIGHTLY} == DIGESTED

    def test_a_failure_that_the_digest_lists_stays_silent(self) -> None:
        """Covers a failure with no failed test, such as a failed setup step."""
        assert self.text(PostApi({"CI / Core": "failure"}), NIGHTLY) == ""

    def test_the_digest_check_changes_nothing(self) -> None:
        api = PostApi({"CI / Core": "failure"})
        self.text(api, NIGHTLY)
        writes = [c for c in api.calls if "-X" in c and c[c.index("-X") + 1] != "GET"]
        assert writes == []

    def test_a_timeout_that_the_digest_leaves_out_posts(self) -> None:
        api = PostApi({"CI / Core": "failure"}, annotation=INFRA)
        assert self.text(api, NIGHTLY) == f"{FAILED}\nFailed job: CI / Core."

    def test_a_failure_that_a_digest_just_posted_posts(self) -> None:
        jobs = {"CI / Core": "failure"}
        probe = PostApi(jobs)
        probe.run = failed_run(NIGHTLY)
        key = digest_key(probe)
        seen = {key: {"at": stamp(START - timedelta(hours=1)), "n": 1}}
        assert self.text(PostApi(jobs, posted=seen), NIGHTLY) != ""

    def test_a_run_too_old_for_a_sweep_posts(self) -> None:
        api = PostApi({"CI / Core": "failure"})
        assert self.text(api, NIGHTLY, hours=7) != ""

    def test_a_run_that_the_digest_cannot_read_posts(self) -> None:
        api = PostApi({"CI / Core": "failure"}, fail=("/runs/9/jobs",))
        assert self.text(api, NIGHTLY) != ""
        api = PostApi({"CI / Core": "failure"}, fail=("report.ci-failures",))
        assert self.text(api, NIGHTLY) != ""


def digest_key(api: PostApi) -> str:
    """Returns the hash under which a digest keeps the one failure of the run."""
    sweeper = triage_failures.Sweep(
        api=api, write=api, repo="o/r", flakes=[], dry_run=True
    )
    result = triage_failures.sweep(sweeper, START, START, {9: 0})
    digest = triage_failures.digest(result, START, "")
    assert digest is not None
    [key] = digest.sent
    return key
