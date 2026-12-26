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
from typing import Any

import pytest

import gh
from rerun_ci import POLL, POLLS, main, rerun

REPO = "synnaxlabs/synnax"
PR = 13431
RUN = 51845674000
SHA = "65b9c2f98509dd29ae1d649a60eb05cc17ac3dbd"
RERUN = f"repos/{REPO}/actions/runs/{RUN}/rerun-failed-jobs"


def state(**changes: Any) -> dict[str, Any]:
    """Returns the pull request and its newest CI run, which failed."""
    return {
        "state": "open",
        "sha": SHA,
        "run": {
            "id": RUN,
            "run_attempt": 1,
            "status": "completed",
            "conclusion": "failure",
            **changes,
        },
    }


ACTIVE = state(status="in_progress", conclusion=None)


class FakeAPI:
    """Answers the `gh api` calls of a rerun. Each sleep goes to the next state, and the
    last state stays."""

    def __init__(self, *states: dict[str, Any]) -> None:
        self.states = list(states)
        self.slept: list[float] = []
        self.writes: list[tuple[str, ...]] = []

    def __call__(self, *args: str, retry: bool = True) -> str:
        if not retry:
            return self.write(*args)
        now = self.states[0]
        if args[0] == f"repos/{REPO}/pulls/{PR}":
            return json.dumps({"state": now["state"], "sha": now["sha"]})
        assert args[0] == (
            f"repos/{REPO}/actions/workflows/ci.yaml/runs"
            f"?head_sha={now['sha']}&event=pull_request&per_page=1"
        )
        return json.dumps(now["run"])

    def write(self, *args: str) -> str:
        """Refuses a rerun of an active run, as GitHub does."""
        if self.states[0]["run"]["status"] != "completed":
            raise subprocess.CalledProcessError(1, "gh")
        self.writes.append(args)
        return ""

    def sleep(self, seconds: float) -> None:
        self.slept.append(seconds)
        if len(self.states) > 1:
            self.states.pop(0)

    def rerun(self, attempt: int = 1) -> str:
        return rerun(self, self.write, REPO, PR, RUN, attempt, self.sleep)


class TestRerun:
    """Tests the rerun of the failed jobs of a CI run."""

    def test_should_rerun_a_run_that_ended(self) -> None:
        api = FakeAPI(state())
        assert api.rerun() == f"Reran the failed jobs of run {RUN} of #{PR}."
        assert api.writes == [(RERUN, "-X", "POST")]
        assert api.slept == []

    def test_should_wait_for_an_active_run_to_end(self) -> None:
        """Should wait as for run 51845674000, whose benchmarks ran on after its OK job
        failed."""
        api = FakeAPI(ACTIVE, ACTIVE, state())
        api.rerun()
        assert api.writes == [(RERUN, "-X", "POST")]
        assert api.slept == [POLL, POLL]

    def test_should_rerun_a_later_attempt_that_failed(self) -> None:
        api = FakeAPI(state(run_attempt=2))
        api.rerun(attempt=2)
        assert len(api.writes) == 1

    @pytest.mark.parametrize(
        ("change", "reason"),
        [
            ({**state(), "state": "closed"}, "closed"),
            ({**state(), "sha": "b" * 40, "run": None}, "not the newest"),
            (state(id=RUN + 1, status="queued", conclusion=None), "not the newest"),
            (
                state(run_attempt=2, status="in_progress", conclusion=None),
                "already restarted",
            ),
            (state(run_attempt=2), "already restarted"),
            (state(conclusion="cancelled"), "ended with cancelled"),
        ],
        ids=["closed", "push", "newer run", "attempt 2", "attempt 2 failed", "cancel"],
    )
    def test_should_stop_when_the_run_needs_no_rerun(
        self, change: dict[str, Any], reason: str
    ) -> None:
        """Should stop at the first check after the change, also during the wait."""
        api = FakeAPI(ACTIVE, change)
        assert reason in api.rerun()
        assert api.writes == []
        assert api.slept == [POLL]

    def test_should_fail_when_the_run_does_not_end(self) -> None:
        api = FakeAPI(ACTIVE)
        with pytest.raises(TimeoutError, match="did not end in 180 minutes"):
            api.rerun()
        assert len(api.slept) == POLLS

    def test_should_fail_when_github_refuses_the_rerun(self) -> None:
        api = FakeAPI(state())

        def refuse(*args: str) -> str:
            raise subprocess.CalledProcessError(1, args)

        with pytest.raises(subprocess.CalledProcessError):
            rerun(api, refuse, REPO, PR, RUN, 1, api.sleep)


class TestMain:
    """Tests the command line."""

    def test_should_rerun_the_run_of_the_arguments(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        api = FakeAPI(state())
        monkeypatch.setattr(gh, "api", api)
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        main(["rerun_ci.py", str(PR), str(RUN), "1"])
        assert api.writes == [(RERUN, "-X", "POST")]
        assert capsys.readouterr().out.startswith("Reran the failed jobs")
