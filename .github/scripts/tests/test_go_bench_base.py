#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
import json
import zipfile
from pathlib import Path
from typing import Any

import pytest

from go_bench_base import Result, State, advance, main, result

BASE_FAIL = "base gorp failed: 'build'"
HEAD_FAIL = "head gorp failed: 'build'"
REPO = 1
FORK = 2
B0 = "b0" * 20
H1 = "a1" * 20
H2 = "a2" * 20
P0 = "c0" * 20
FORKED = "f0" * 20


def zipped(state: dict[str, object]) -> bytes:
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as z:
        z.writestr("state.json", json.dumps(state))
    return buf.getvalue()


def nightly(
    run_id: int,
    head: str,
    state: dict[str, object],
    event: str = "schedule",
    repository: int = REPO,
    path: str = ".github/workflows/nightly.yaml",
) -> tuple[dict[str, Any], dict[str, Any], dict[str, object]]:
    """Returns an artifact that a run left, the run, and the state in the artifact."""
    artifact = {
        "id": run_id * 10,
        "expired": False,
        "workflow_run": {
            "id": run_id,
            "head_sha": head,
            "head_branch": "main",
            "head_repository_id": repository,
            "repository_id": REPO,
        },
    }
    run = {
        "id": run_id,
        "head_sha": head,
        "head_branch": "main",
        "event": event,
        "path": path,
        "head_repository": {"id": repository},
        "repository": {"id": REPO},
    }
    return artifact, run, state


class FakeApi:
    """Answers the calls of one run that follows runs that left a state."""

    def __init__(
        self,
        state: dict[str, object] | None,
        jobs: dict[str, str],
        notes: dict[str, list[str]],
        status: str = "ahead",
        others: list[tuple[dict[str, Any], dict[str, Any], dict[str, object]]]
        | None = None,
    ) -> None:
        self.runs = list(others or [])
        if state is not None:
            self.runs.append(nightly(9, H1, state))
        self.jobs, self.notes, self.status = jobs, notes, status
        self.benched: list[str] = []

    def __call__(self, *args: str) -> bytes:
        url = next(a for a in args if a.startswith("repos/"))
        if "artifacts?" in url:
            return "\n".join(json.dumps(a) for a, _, _ in self.runs).encode()
        if url.endswith("/zip"):
            return next(
                zipped(s) for a, _, s in self.runs if url.endswith(f"/{a['id']}/zip")
            )
        if url.endswith("/jobs?per_page=100"):
            self.benched.append(url.split("/")[-2])
            return "\n".join(
                json.dumps({"name": f"Go benchmarks / {n}", "conclusion": c, "id": n})
                for n, c in self.jobs.items()
            ).encode()
        if "/annotations" in url:
            job = url.split("/")[-2]
            return json.dumps(
                [{"message": m} for m in self.notes.get(job, [])]
            ).encode()
        if "/actions/runs/" in url:
            return json.dumps(
                next(r for _, r, _ in self.runs if url.endswith(f"/{r['id']}"))
            ).encode()
        if "/commits/" in url:
            return json.dumps({"parents": [{"sha": P0}]}).encode()
        if "/compare/" in url:
            return json.dumps({"status": self.status}).encode()
        raise AssertionError(f"unexpected call {args}")


class TestResult:
    """Tests reading what the bench of a run did."""

    def test_should_compare_when_both_jobs_pass(self) -> None:
        jobs = {"Bench": "success", "Confirm": "success"}
        assert result(jobs, {}) == (Result.COMPARED, [])

    def test_should_compare_when_confirm_fails_only_on_regressions(self) -> None:
        jobs = {"Bench": "success", "Confirm": "failure"}
        notes = {"Confirm": ["gorp Get regressed"]}
        assert result(jobs, notes) == (Result.COMPARED, [])

    def test_should_not_take_a_regression_of_bench_for_one_of_confirm(self) -> None:
        jobs = {"Bench": "success", "Confirm": "failure"}
        notes = {"Bench": ["gorp Get regressed"], "Confirm": []}
        assert result(jobs, notes) == (Result.BROKEN, [])

    @pytest.mark.parametrize("bench", ["failure", "cancelled", "timed_out"])
    def test_should_break_when_bench_did_not_pass(self, bench: str) -> None:
        assert result({"Bench": bench}, {})[0] is Result.BROKEN

    def test_should_break_on_a_head_failure(self) -> None:
        jobs = {"Bench": "success", "Confirm": "skipped"}
        assert result(jobs, {"Bench": [HEAD_FAIL]})[0] is Result.BROKEN

    def test_should_skip_when_the_bench_did_not_run(self) -> None:
        assert result({}, {})[0] is Result.SKIPPED

    def test_should_name_the_packages_whose_base_failed(self) -> None:
        jobs = {"Bench": "success", "Confirm": "skipped"}
        assert result(jobs, {"Bench": [BASE_FAIL]}) == (Result.COMPARED, ["gorp"])


class TestAdvance:
    """Tests moving the base after a run."""

    def test_should_move_the_base_to_a_head_that_compared(self) -> None:
        assert advance(State("b"), "h", Result.COMPARED, []) == (State("h"), [])

    @pytest.mark.parametrize("res", [Result.BROKEN, Result.SKIPPED])
    def test_should_keep_the_state_when_the_run_did_not_compare(
        self, res: Result
    ) -> None:
        assert advance(State("b", 1), "h", res, ["gorp"]) == (State("b", 1), [])

    def test_should_keep_the_base_on_one_base_failure(self) -> None:
        state, warnings = advance(State("b"), "h", Result.COMPARED, ["gorp"])
        assert state == State("b", 1)
        assert warnings == ["The base b failed for gorp, so the next run keeps it."]

    def test_should_move_the_base_on_a_second_base_failure(self) -> None:
        state, warnings = advance(State("b", 1), "h", Result.COMPARED, ["gorp"])
        assert state == State("h")
        assert len(warnings) == 1
        assert "No run compared gorp from b to h." in warnings[0]

    def test_should_reset_the_count_on_a_success_between_two_failures(self) -> None:
        state, _ = advance(State("b"), "h1", Result.COMPARED, ["gorp"])
        state, _ = advance(state, "h2", Result.COMPARED, [])
        assert state == State("h2")
        state, _ = advance(state, "h3", Result.COMPARED, ["gorp"])
        assert state == State("h2", 1)


class TestMain:
    """Tests the base that a run prints and the state that it writes."""

    def run(
        self, api: FakeApi, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> tuple[Any, Any]:
        out = tmp_path / "state.json"
        assert main(["o/r", "11", H2, str(out)], api) == 0
        return capsys.readouterr(), json.loads(out.read_text())

    def test_should_start_from_the_parent_with_no_earlier_state(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        cap, state = self.run(FakeApi(None, {}, {}), tmp_path, capsys)
        assert cap.out == f"{P0}\n"
        assert state == {"base": P0, "failures": 0}

    def test_should_keep_the_base_and_warn_on_one_base_failure(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        jobs = {"Bench": "success", "Confirm": "skipped"}
        api = FakeApi({"base": B0, "failures": 0}, jobs, {"Bench": [BASE_FAIL]})
        cap, state = self.run(api, tmp_path, capsys)
        assert cap.out == f"{B0}\n"
        assert state == {"base": B0, "failures": 1}
        assert f"::warning::The base {B0[:10]} failed for gorp" in cap.err

    def test_should_move_the_base_on_a_second_base_failure(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        jobs = {"Bench": "success", "Confirm": "skipped"}
        api = FakeApi({"base": B0, "failures": 1}, jobs, {"Bench": [BASE_FAIL]})
        cap, state = self.run(api, tmp_path, capsys)
        assert cap.out == f"{H1}\n"
        assert state == {"base": H1, "failures": 0}
        assert f"No run compared gorp from {B0[:10]} to {H1[:10]}." in cap.err

    def test_should_print_no_base_when_the_head_is_not_ahead(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        jobs = {"Bench": "success", "Confirm": "skipped"}
        api = FakeApi({"base": B0}, jobs, {}, status="identical")
        cap, state = self.run(api, tmp_path, capsys)
        assert cap.out == "\n"
        assert state == {"base": H1, "failures": 0}

    @pytest.mark.parametrize(
        "other",
        [
            nightly(
                10, FORKED, {"base": FORKED}, event="pull_request", repository=FORK
            ),
            nightly(10, FORKED, {"base": FORKED}, repository=FORK),
        ],
        ids=["fork pull request", "fork run that claims a schedule"],
    )
    def test_should_ignore_the_state_of_a_fork(
        self,
        other: tuple[dict[str, Any], dict[str, Any], dict[str, object]],
        tmp_path: Path,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        jobs = {"Bench": "success", "Confirm": "success"}
        api = FakeApi({"base": B0}, jobs, {}, others=[other])
        cap, state = self.run(api, tmp_path, capsys)
        assert api.benched == ["9"]
        assert cap.out == f"{H1}\n"
        assert state == {"base": H1, "failures": 0}

    @pytest.mark.parametrize(
        "other",
        [
            nightly(10, FORKED, {"base": FORKED}, event="workflow_dispatch"),
            nightly(10, FORKED, {"base": FORKED}, event="push"),
            nightly(10, FORKED, {"base": FORKED}, path=".github/workflows/x.yaml"),
        ],
        ids=["dispatch", "push", "other workflow"],
    )
    def test_should_ignore_the_state_of_a_run_that_is_not_a_scheduled_nightly(
        self,
        other: tuple[dict[str, Any], dict[str, Any], dict[str, object]],
        tmp_path: Path,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        jobs = {"Bench": "success", "Confirm": "success"}
        api = FakeApi({"base": B0}, jobs, {}, others=[other])
        cap, state = self.run(api, tmp_path, capsys)
        assert api.benched == ["9"]
        assert cap.out == f"{H1}\n"
        assert state == {"base": H1, "failures": 0}

    @pytest.mark.parametrize(
        "base", ["main", "b0", "B0" * 20, "--upload-pack=x", "b0" * 20 + "\n", 7]
    )
    def test_should_refuse_a_state_whose_base_is_not_a_commit_sha(
        self, base: object, tmp_path: Path
    ) -> None:
        jobs = {"Bench": "success", "Confirm": "skipped"}
        api = FakeApi({"base": base}, jobs, {"Bench": [BASE_FAIL]})
        with pytest.raises(ValueError, match="is not a commit SHA"):
            main(["o/r", "11", H2, str(tmp_path / "state.json")], api)
