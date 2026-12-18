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
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH

from rerun_merge_group import flaky, main, rerun

REPO = "synnaxlabs/synnax"
SHA = "3093bd27db85d64278c500519514697fb895b27b"
REF = f"gh-readonly-queue/main/pr-10015-{'a' * 40}"
RUN = 43090120253


def jobs(*rows: tuple[str, str]) -> list[dict[str, Any]]:
    return [{"name": name, "conclusion": conclusion} for name, conclusion in rows]


# A Console shard failed, and Fail fast cancelled the rest.
FLAKE = jobs(
    ("Changes", "success"),
    ("Console / Test (ubuntu-latest, 2/3)", "failure"),
    ("Core / Test (ubuntu-latest)", "cancelled"),
    ("Fail fast", "failure"),
    ("OK", "failure"),
)


class TestFlaky:
    """Tests the choice between a rerun and a stable failure."""

    def test_should_be_true_for_a_failed_test(self) -> None:
        assert flaky(FLAKE)

    def test_should_be_true_when_only_jobs_without_checks_failed(self) -> None:
        assert flaky(jobs(("Fail fast", "failure"), ("OK", "failure")))

    def test_should_be_true_for_a_timed_out_test(self) -> None:
        assert flaky(jobs(("Integration / Test (linux) / driver", "timed_out")))

    @pytest.mark.parametrize(
        "name",
        [
            "Driver / Lint",
            "Format / Check formatting",
            "Copyright / Check copyright headers",
            "Oracle codegen",
            "Exports (go)",
            "Dead code (py)",
            "Knip",
            "Cesium / Lint (linux)",
            "Stylelint",
            "Release notes",
        ],
    )
    def test_should_be_false_for_a_failed_stable_check(self, name: str) -> None:
        assert not flaky([*FLAKE, *jobs((name, "failure"))])

    @pytest.mark.parametrize(
        "name",
        [
            "ESLint config / Test (ubuntu-latest)",
            "Stylelint config / Test (ubuntu-latest)",
            "Changes",
            "Desktop shell audit",
            "Dependency review",
        ],
    )
    def test_should_be_true_for_a_job_that_only_names_a_check(self, name: str) -> None:
        assert flaky([*FLAKE, *jobs((name, "failure"))])

    def test_should_ignore_a_stable_check_that_fail_fast_cancelled(self) -> None:
        assert flaky([*FLAKE, *jobs(("Driver / Lint", "cancelled"))])


class FakeAPI:
    """Answers the `gh api` calls of a rerun and records them."""

    def __init__(self, **run: Any) -> None:
        self.run = {
            "status": "completed",
            "conclusion": "cancelled",
            "event": "merge_group",
            "run_attempt": 1,
            "head_branch": REF,
            "head_sha": SHA,
            **run,
        }
        self.pending = 0
        self.ref: str | None = SHA
        self.jobs = FLAKE
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args)
        path = args[0]
        if path == f"repos/{REPO}/actions/runs/{RUN}":
            if self.pending:
                self.pending -= 1
                return json.dumps({**self.run, "status": "in_progress"})
            return json.dumps(self.run)
        if path == f"repos/{REPO}/git/ref/heads/{REF}":
            if self.ref is None:
                raise subprocess.CalledProcessError(
                    1, "gh_api.sh", stderr="gh: Not Found (HTTP 404)"
                )
            return self.ref + "\n"
        if path.endswith("/jobs?per_page=100"):
            return "".join(json.dumps(j) + "\n" for j in self.jobs)
        if path.endswith("/rerun-failed-jobs"):
            return ""
        raise AssertionError(f"unexpected call: {args}")

    @property
    def reran(self) -> bool:
        return any(c[0].endswith("/rerun-failed-jobs") for c in self.calls)


def call(api: FakeAPI) -> str:
    return rerun(api, REPO, RUN, sleep=lambda _: None)


class TestRerun:
    """Tests the rules that decide a rerun."""

    def test_should_rerun_a_flaky_first_attempt_in_the_queue(self) -> None:
        api = FakeAPI()
        line = call(api)
        assert api.reran
        assert "Console / Test (ubuntu-latest, 2/3)" in line

    def test_should_wait_for_the_run_to_complete(self) -> None:
        api = FakeAPI()
        api.pending = 3
        call(api)
        assert api.reran

    def test_should_fail_when_the_run_does_not_complete(self) -> None:
        api = FakeAPI()
        api.pending = 1000
        with pytest.raises(TimeoutError):
            call(api)
        assert not api.reran

    def test_should_not_rerun_a_later_attempt(self) -> None:
        api = FakeAPI(run_attempt=2)
        assert "attempt 2" in call(api)
        assert not api.reran

    def test_should_not_rerun_a_run_that_passed(self) -> None:
        api = FakeAPI(conclusion="success")
        call(api)
        assert not api.reran

    def test_should_not_rerun_a_run_that_is_not_a_merge_group(self) -> None:
        api = FakeAPI(event="pull_request")
        call(api)
        assert not api.reran

    def test_should_not_rerun_when_the_queue_ref_is_gone(self) -> None:
        api = FakeAPI()
        api.ref = None
        assert "destroyed" in call(api)
        assert not api.reran

    def test_should_not_rerun_when_the_queue_ref_moved(self) -> None:
        api = FakeAPI()
        api.ref = "b" * 40
        assert "destroyed" in call(api)
        assert not api.reran

    def test_should_not_rerun_a_stable_failure(self) -> None:
        api = FakeAPI()
        api.jobs = [*FLAKE, *jobs(("Oracle codegen", "failure"))]
        assert "stable check" in call(api)
        assert not api.reran

    def test_should_raise_on_a_ref_error_that_is_not_a_404(self) -> None:
        api = FakeAPI()

        def fail(*args: str) -> str:
            if "git/ref" in args[0]:
                raise subprocess.CalledProcessError(
                    1, "gh_api.sh", stderr="gh: API rate limit exceeded (HTTP 403)"
                )
            return api(*args)

        with pytest.raises(subprocess.CalledProcessError):
            rerun(fail, REPO, RUN, sleep=lambda _: None)
        assert not api.reran

    def test_should_raise_on_another_ref_error(self) -> None:
        api = FakeAPI()

        def fail(*args: str) -> str:
            if "git/ref" in args[0]:
                raise subprocess.CalledProcessError(75, "gh_api.sh")
            return api(*args)

        with pytest.raises(subprocess.CalledProcessError):
            rerun(fail, REPO, RUN, sleep=lambda _: None)
        assert not api.reran


class TestMain:
    """Tests the entry point and its calls of gh_api.sh."""

    def env(self, gh: FakeGH, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setenv("PATH", f"{gh.bin_dir}:{os.environ['PATH']}")
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setenv("GH_API_RETRY_DELAY", "0")

    def test_should_print_the_rerun(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        gh = FakeGH(tmp_path)
        gh.serve(f"api repos/{REPO}/actions/runs/{RUN}", FakeAPI().run)
        gh.serve("api */git/ref/heads/*", {"object": {"sha": SHA}})
        gh.serve("api */jobs?per_page=100", {"jobs": FLAKE})
        gh.serve("api */rerun-failed-jobs")
        self.env(gh, monkeypatch)
        main(["rerun_merge_group.py", str(RUN)])
        assert capsys.readouterr().out.startswith(f"Reran the failed jobs of run {RUN}")

    def test_should_keep_the_stderr_of_a_failed_call(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        gh = FakeGH(tmp_path)
        gh.fail("api *", "gh: Not Found (HTTP 404)")
        self.env(gh, monkeypatch)
        with pytest.raises(subprocess.CalledProcessError) as e:
            main(["rerun_merge_group.py", str(RUN)])
        assert "HTTP 404" in e.value.stderr
