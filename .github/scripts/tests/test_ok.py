#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import http.client
import importlib.util
import urllib.error
from collections.abc import Callable
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / "ok.py"
_spec = importlib.util.spec_from_file_location("ok", SCRIPT)
assert _spec is not None and _spec.loader is not None
ok = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ok)

OWN = ".github/workflows/ok.yaml"
PR = ok.PullRequest(10, "synnaxlabs/synnax", "feature")


def run(
    id: int,
    workflow: int,
    status: str = "completed",
    conclusion: str | None = "success",
    path: str = ".github/workflows/test.x.yaml",
    prs: list[int] | None = None,
    head: tuple[str, str] = ("synnaxlabs/synnax", "feature"),
) -> dict:
    return {
        "id": id,
        "workflow_id": workflow,
        "name": f"workflow {workflow}",
        "path": path,
        "status": status,
        "conclusion": conclusion,
        "html_url": f"https://example.com/{id}",
        "pull_requests": [{"number": n} for n in ([10] if prs is None else prs)],
        "head_repository": {"full_name": head[0]},
        "head_branch": head[1],
    }


class Clock:
    def __init__(self) -> None:
        self.now = 0.0

    def __call__(self) -> float:
        return self.now

    def sleep(self, seconds: float) -> None:
        self.now += seconds


def wait(polls: list[list[dict] | Exception]) -> tuple[bool, float, list[str]]:
    """Runs the wait loop against a list of poll results. The last result repeats."""
    clock = Clock()
    logs: list[str] = []
    calls = iter(range(10**6))

    def fetch() -> list[dict]:
        result = polls[min(next(calls), len(polls) - 1)]
        if isinstance(result, Exception):
            raise result
        return result

    passed = ok.wait(fetch, PR, OWN, clock, clock.sleep, logs.append)
    return passed, clock.now, logs


class TestLatest:
    def test_keeps_the_newest_run_of_each_workflow(self) -> None:
        runs = ok.latest([run(1, 7, conclusion="cancelled"), run(2, 7)], PR, OWN)
        assert [r["id"] for r in runs] == [2]

    def test_drops_the_ok_workflow(self) -> None:
        assert ok.latest([run(1, 7, path=OWN)], PR, OWN) == []

    def test_drops_runs_of_another_pull_request(self) -> None:
        other = run(2, 7, conclusion="failure", prs=[11])
        assert [r["id"] for r in ok.latest([run(1, 7), other], PR, OWN)] == [1]

    def test_keeps_a_fork_run_of_the_head_branch(self) -> None:
        fork = run(1, 7, prs=[])
        assert ok.latest([fork], PR, OWN) == [fork]

    def test_drops_a_fork_run_of_another_branch(self) -> None:
        fork = run(1, 7, prs=[], head=("someone/synnax", "feature"))
        assert ok.latest([fork], PR, OWN) == []


class TestDecide:
    def test_passes_success_skipped_and_neutral(self) -> None:
        runs = [
            run(1, 1),
            run(2, 2, conclusion="skipped"),
            run(3, 3, conclusion="neutral"),
        ]
        assert ok.decide(runs).state == "success"

    def test_passes_with_no_runs(self) -> None:
        assert ok.decide([]).state == "success"

    def test_fails_on_each_bad_conclusion(self) -> None:
        for conclusion in [
            "failure",
            "cancelled",
            "timed_out",
            "action_required",
            "startup_failure",
            "stale",
        ]:
            verdict = ok.decide([run(1, 1), run(2, 2, conclusion=conclusion)])
            assert verdict.state == "failure", conclusion
            assert conclusion in verdict.lines[0]

    def test_a_failure_wins_over_an_open_run(self) -> None:
        runs = [run(1, 1, conclusion="failure"), run(2, 2, "in_progress", None)]
        assert ok.decide(runs).state == "failure"

    def test_is_pending_while_a_run_is_open(self) -> None:
        for status in ["queued", "in_progress", "waiting", "requested", "pending"]:
            assert ok.decide([run(1, 1, status, None)]).state == "pending", status


class TestWait:
    def test_passes_after_the_settle_time(self) -> None:
        passed, now, _ = wait([[run(1, 1)]])
        assert passed
        assert now >= ok.SETTLE_SECONDS

    def test_fails_at_once_on_a_failed_run(self) -> None:
        passed, now, logs = wait([[run(1, 1, conclusion="failure")]])
        assert not passed
        assert now == 0
        assert "https://example.com/1" in logs[1]

    def test_waits_for_an_open_run(self) -> None:
        open_run = run(1, 1, "in_progress", None)
        passed, now, _ = wait([[open_run]] * 10 + [[run(1, 1)]])
        assert passed
        assert now >= 10 * ok.POLL_SECONDS

    def test_waits_for_a_run_that_is_listed_late(self) -> None:
        late = run(2, 2, conclusion="failure")
        passed, _, _ = wait([[run(1, 1)]] * 2 + [[run(1, 1), late]])
        assert not passed

    def test_needs_the_same_runs_on_two_polls(self) -> None:
        polls: list[list[dict] | Exception] = [[run(1, 1)]] * 2
        polls += [[run(1, 1), run(2, 2)]]
        _, now, _ = wait(polls)
        assert now == 3 * ok.POLL_SECONDS

    def test_retries_a_failed_api_call(self) -> None:
        error = urllib.error.URLError("down")
        passed, _, logs = wait([error, error, [run(1, 1)]])
        assert passed
        assert any("retrying" in line for line in logs)

    def test_retries_a_truncated_or_malformed_response(self) -> None:
        for error in [
            http.client.IncompleteRead(b""),
            ValueError("not JSON"),
            KeyError("workflow_runs"),
        ]:
            passed, _, _ = wait([error, [run(1, 1)]])
            assert passed, error

    def test_fails_when_the_api_never_answers(self) -> None:
        passed, now, logs = wait([urllib.error.URLError("down")])
        assert not passed
        assert now >= ok.TIMEOUT_SECONDS
        assert any("timed out" in line for line in logs)

    def test_fails_when_a_run_never_finishes(self) -> None:
        passed, now, logs = wait([[run(1, 1, "queued", None)]])
        assert not passed
        assert now >= ok.TIMEOUT_SECONDS
        assert "workflow 1: queued" in logs[-1]


def test_main_rejects_a_short_sha() -> None:
    main: Callable[[list[str]], int] = ok.main
    assert main(["ok.py", "abc", "10", "synnaxlabs/synnax", "feature", OWN]) == 2
