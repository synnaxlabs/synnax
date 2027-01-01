#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import re
import subprocess
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest
import yaml

import gh
import rerun_outage
from rerun_outage import (
    DISPATCH,
    RUNS_QUERY,
    TEMPFAIL,
    WORKFLOWS,
    candidates,
    fault,
    main,
    outage,
    sweep,
)

REPO = "synnaxlabs/synnax"
NOW = datetime(2026, 12, 18, 20, 30, tzinfo=UTC)
CHECKOUT = "Checkout the default branch scripts"
LOGS = Path(__file__).parent / "fixtures" / "rerun_outage"


def log_of(name: str) -> str:
    return (LOGS / f"{name}.txt").read_text()


def run(
    id: int,
    sha: str = "a" * 40,
    *,
    workflow: str = "ci.yaml",
    title: str = "Title",
    updated_at: str = "2026-12-18T20:05:00Z",
    run_attempt: int = 1,
    status: str = "completed",
    conclusion: str | None = "failure",
) -> dict[str, Any]:
    return {
        "id": id,
        "node_id": f"node{id}",
        "path": f".github/workflows/{workflow}",
        "event": WORKFLOWS[workflow].event if workflow in WORKFLOWS else "push",
        "display_title": title,
        "status": status,
        "conclusion": conclusion,
        "run_attempt": run_attempt,
        "head_sha": sha,
        "updated_at": updated_at,
    }


def job(
    name: str, conclusion: str | None, step: str | None = None, id: int = 1
) -> dict[str, Any]:
    """Returns a job that failed at step. A job with a conclusion had a runner."""
    return {
        "id": id,
        "name": name,
        "conclusion": conclusion,
        "runner_id": conclusion and 1001,
        "steps": [
            {"name": "Set up job", "conclusion": "success"},
            *([{"name": step, "conclusion": "failure"}] if step else []),
        ],
    }


OK_FAILED = job("OK", "failure", "Fail on a failed or cancelled job")
# Run 43090120253 of the outage on 2026-11-11: every job passed and OK got no runner.
NO_RUNNER = [job("Changes", "success"), job("Core / Test", "skipped"), job("OK", None)]
# Run 50377973812 of the outage on 2026-12-18.
CUT = [
    job("Changes", "failure", "Run actions/checkout@3d3c42e5aac5ba"),
    job("Format / Check formatting", "failure", "Run actions/checkout@3d3c42e5aac5ba"),
    job("Core / Test", "skipped"),
    OK_FAILED,
]
# Run 50426245467: a real failure.
REAL = [job("CI scripts / Test", "failure", "Test"), OK_FAILED]


def no_log(_: dict[str, Any]) -> str:
    raise AssertionError("the log must not be read")


def refused(_: dict[str, Any]) -> str:
    return log_of("checkout_refused")


class TestFault:
    """Tests the reading of the log of a failed job."""

    @pytest.mark.parametrize(
        "name", ["checkout_refused", "checkout_cut", "checkout_ssl_timeout"]
    )
    def test_should_find_the_fault_of_a_checkout(self, name: str) -> None:
        assert fault(CHECKOUT, log_of(name))

    def test_should_find_a_checkout_that_timed_out(self) -> None:
        head = log_of("checkout_refused").splitlines()[0]
        assert fault(CHECKOUT, f"{head}\n##[error]The action has timed out.\n")

    @pytest.mark.parametrize(
        "error",
        [
            "##[error]fatal: couldn't find remote ref refs/pull/1/merge",
            "##[error]No space left on device : '/_work/synnax'",
            "fatal: unable to access 'https://github.com/a/b/': "
            "The requested URL returned error: 403",
        ],
    )
    def test_should_not_blame_github_for_another_checkout_error(
        self, error: str
    ) -> None:
        """Should hold even when a fault came before the error."""
        assert not fault(CHECKOUT, f"{log_of('checkout_refused')}{error}\n")

    def test_should_not_take_a_cut_pack_alone_as_a_fault(self) -> None:
        head = log_of("checkout_refused").splitlines()[0]
        assert not fault(CHECKOUT, f"{head}\n##[error]fatal: early EOF\n")

    def test_should_read_the_last_try_of_a_checkout(self) -> None:
        head = log_of("checkout_refused").splitlines()[0]
        real = f"{head}\n##[error]fatal: couldn't find remote ref main\n"
        assert not fault(CHECKOUT, log_of("checkout_refused") + real)

    @pytest.mark.parametrize("name", ["api_503", "api_status_75", "api_python"])
    def test_should_find_the_fault_of_a_request(self, name: str) -> None:
        assert fault("Turn auto-merge on or off", log_of(name))

    @pytest.mark.parametrize(
        "line",
        ["##[error]The App has no workflows permission", "no open pull request"],
    )
    def test_should_not_blame_github_for_an_error_after_a_fault(
        self, line: str
    ) -> None:
        end = "##[error]Process completed with exit code 1."
        log = log_of("api_503").replace(end, f"{line}\n{end}")
        assert not fault("Turn auto-merge on or off", log)

    def test_should_not_blame_github_for_a_failed_test(self) -> None:
        log = (
            "##[group]Run uv run pytest\n##[endgroup]\ngh: HTTP 503\n"
            "FAILED tests/test_gh_api.py::test_retry\n1 failed\n"
            "##[error]Process completed with exit code 1.\n"
        )
        assert not fault("Test", log)

    def test_should_be_false_without_a_log(self) -> None:
        assert not fault(CHECKOUT, "")
        assert not fault("Classify", "")


class TestOutage:
    """Tests the decision for one run and its jobs."""

    def test_should_be_true_when_ok_got_no_runner(self) -> None:
        assert outage(run(1), NO_RUNNER, no_log)

    def test_should_be_true_when_only_ok_and_the_shepherd_failed(self) -> None:
        jobs = [
            job("Console / Test", None),
            OK_FAILED,
            job("Wake the shepherd", "failure", CHECKOUT),
        ]
        assert outage(run(1), jobs, no_log)

    def test_should_be_true_when_a_job_without_a_runner_was_cancelled(self) -> None:
        cancelled = {**job("Knip", "cancelled"), "runner_id": None}
        assert outage(run(1), [cancelled, OK_FAILED], no_log)

    def test_should_be_true_when_each_failed_checkout_was_cut(self) -> None:
        assert outage(run(1), CUT, refused)

    def test_should_be_false_when_one_job_really_failed(self) -> None:
        jobs = [*CUT, job("Core / Test", "failure", "Test")]
        assert not outage(run(1), jobs, no_log)

    def test_should_be_false_when_the_log_shows_no_fault(self) -> None:
        assert not outage(run(1), CUT, lambda _: "")

    @pytest.mark.parametrize(
        "extra",
        [
            job("Knip", "cancelled"),
            job("Knip", "timed_out", CHECKOUT),
            job("x / OK", "failure", "Test"),
            job("Knip", "failure"),
        ],
    )
    def test_should_be_false_for_another_failure(self, extra: dict[str, Any]) -> None:
        assert not outage(run(1), [*CUT, extra], no_log)

    def test_should_skip_the_codeql_gate_that_an_analysis_failed(self) -> None:
        gate = job("CodeQL gate", "failure", "Fail when an analysis did not finish")
        changes = job("Changes", "failure", "Run actions/checkout@3d3c42e5aac5ba")
        codeql = run(1, workflow="codeql.yaml")
        assert outage(codeql, [changes, gate], refused)
        assert not outage(codeql, [gate], no_log)

    @pytest.mark.parametrize(
        ("workflow", "gate", "needs_step"),
        [
            ("ci.yaml", "OK", "Fail on a failed or cancelled job"),
            ("codeql.yaml", "CodeQL gate", "Fail when an analysis did not finish"),
        ],
    )
    @pytest.mark.parametrize("no_runner", [None, "cancelled"])
    @pytest.mark.parametrize(
        ("checks", "gate_ran", "expected"),
        [
            (["passed", "passed"], False, True),
            (["passed", "no runner"], False, True),
            (["passed", "no runner"], True, True),
            (["no runner", "no runner"], False, True),
            (["no runner", "no runner"], True, True),
            (["cut", "no runner"], False, True),
            (["cut", "no runner"], True, True),
            (["cut", "passed"], False, True),
            (["cut", "passed"], True, True),
            (["real", "no runner"], False, False),
            (["real", "no runner"], True, False),
            (["real", "passed"], False, False),
            (["stopped", "no runner"], False, False),
            (["stopped", "no runner"], True, False),
        ],
    )
    def test_should_decide_each_mix_of_jobs_with_and_without_a_runner(
        self,
        workflow: str,
        gate: str,
        needs_step: str,
        no_runner: str | None,
        checks: list[str],
        gate_ran: bool,
        expected: bool,
    ) -> None:
        def state(name: str, state: str) -> dict[str, Any]:
            return {
                "passed": job(name, "success"),
                "no runner": {**job(name, no_runner), "runner_id": None},
                "cut": job(name, "failure", CHECKOUT),
                "real": job(name, "failure", "Test"),
                # It got a runner and then was cancelled.
                "stopped": job(name, "cancelled"),
            }[state]

        jobs = [state(f"Check {i}", c) for i, c in enumerate(checks)]
        jobs.append(
            job(gate, "failure", needs_step) if gate_ran else state(gate, "no runner")
        )
        assert outage(run(1, workflow=workflow), jobs, refused) == expected

    @pytest.mark.parametrize("workflow", [w for w in WORKFLOWS if w != "ci.yaml"])
    def test_should_be_true_when_the_only_job_got_no_runner(
        self, workflow: str
    ) -> None:
        jobs = [job("Relay", None), job("Hold", "skipped")]
        assert outage(run(1, workflow=workflow), jobs, no_log)

    @pytest.mark.parametrize("step", ["Start Review - Sedosaur", "Start Merge - Hold"])
    def test_should_be_false_for_a_dispatch_that_must_not_repeat(
        self, step: str
    ) -> None:
        relay = run(1, workflow="relay.pull-request.yaml")
        assert not outage(relay, [job("Relay", "failure", step)], no_log)
        assert outage(relay, [job("Relay", "failure", CHECKOUT)], refused)

    def test_should_be_false_for_a_run_without_jobs(self) -> None:
        assert not outage(run(1), [], no_log)

    @pytest.mark.parametrize(
        "changed",
        [
            {"run_attempt": 2},
            {"status": "in_progress", "conclusion": None},
            {"conclusion": "success"},
            {"conclusion": "cancelled"},
        ],
    )
    def test_should_be_false_for_a_run_that_is_no_failed_first_attempt(
        self, changed: dict[str, Any]
    ) -> None:
        assert not outage({**run(1), **changed}, NO_RUNNER, no_log)


def pull(number: int, sha: str = "a" * 40, *labels: str) -> dict[str, Any]:
    return {"number": number, "headRefOid": sha, "labels": list(labels)}


class TestCandidates:
    """Tests the choice of the runs to read the jobs of."""

    def ids(self, runs: list[dict[str, Any]], *pulls: dict[str, Any]) -> list[int]:
        return [r["id"] for r in candidates(runs, list(pulls))]

    def test_should_keep_a_first_attempt_on_an_open_head(self) -> None:
        assert self.ids([run(1)], pull(7)) == [1]

    def test_should_drop_a_run_of_no_open_head(self) -> None:
        assert self.ids([run(1)], pull(7, "b" * 40)) == []

    def test_should_drop_a_run_of_a_held_pull_request(self) -> None:
        assert self.ids([run(1)], pull(7, "a" * 40, "hold"), pull(8)) == []

    def test_should_drop_a_run_of_another_workflow(self) -> None:
        other = run(1, workflow="merge.hold.yaml")
        assert self.ids([other], pull(7)) == []

    def test_should_drop_a_run_of_another_event(self) -> None:
        queued = {**run(1), "event": "merge_group"}
        assert self.ids([queued], pull(7)) == []

    def test_should_keep_only_the_newest_run_of_a_head_and_workflow(self) -> None:
        runs = [run(3), run(2), run(1, workflow="codeql.yaml")]
        assert self.ids(runs, pull(7)) == [3, 1]

    def test_should_drop_a_head_whose_newest_run_is_a_later_attempt(self) -> None:
        assert self.ids([run(2, run_attempt=2), run(1)], pull(7)) == []

    @pytest.mark.parametrize(
        "workflow", ["relay.review.yaml", "relay.review-comment.yaml"]
    )
    def test_should_keep_each_relay_run(self, workflow: str) -> None:
        runs = [run(i, workflow=workflow) for i in (2, 1)]
        assert self.ids(runs, pull(7)) == [2, 1]

    def test_should_find_the_pull_request_of_a_dispatch_by_its_title(self) -> None:
        runs = [
            run(4, workflow="merge.auto.yaml", title="Merge - Auto #7"),
            run(3, workflow="merge.auto.yaml", title="Merge - Auto #7"),
            run(2, workflow="merge.auto.yaml", title="Merge - Auto #9"),
            run(1, workflow="check.review.yaml", title="Check - Review"),
        ]
        assert self.ids(runs, pull(7)) == [4]


class FakeAPI:
    """Answers the `gh api` calls of a sweep and records them. Each run is the newest of
    its head, and each pull request is open and outside the merge queue."""

    def __init__(self, *runs: dict[str, Any]) -> None:
        self.runs = list(runs)
        self.jobs: dict[int, list[dict[str, Any]]] = {r["id"]: CUT for r in runs}
        self.log = log_of("checkout_refused")
        # The newest run of each workflow.
        self.newest = {r["path"].split("/")[-1]: r["id"] for r in runs}
        self.pull: dict[str, Any] = {}
        self.queued: set[int] = set()
        self.suites = True
        # The exit status of a call, by a pattern of its path.
        self.errors: dict[str, int] = {}
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args)
        path = args[0]
        for pattern, status in self.errors.items():
            if re.search(pattern, path):
                raise subprocess.CalledProcessError(status, "gh_api.sh")
        if path == "graphql":
            if args[2] == f"query={RUNS_QUERY}":
                ids = [a.removeprefix("ids[]=node") for a in args if "ids[]=" in a]
                return json.dumps({"data": {"nodes": [self.node(int(i)) for i in ids]}})
            numbers = re.findall(r"p(\d+):", args[2])
            pulls = {f"p{n}": self.state(int(n)) for n in numbers}
            return json.dumps({"data": {"repository": pulls}})
        if path.endswith(("/rerun", "/rerun-failed-jobs")):
            return ""
        if path.endswith("/logs"):
            return self.log
        if "/jobs?" in path:
            return lines(self.jobs[int(path.split("/")[-2])])
        if "head_sha=" in path:
            return f"{self.newest[path.split('/')[5]]}\n"
        return lines(self.runs)

    def node(self, id: int) -> dict[str, Any]:
        if not self.suites:
            return {}
        checks = [
            {
                "name": j["name"],
                "conclusion": j["conclusion"].upper(),
                "steps": {
                    "nodes": [
                        {**s, "conclusion": s["conclusion"].upper()} for s in j["steps"]
                    ]
                },
            }
            for j in self.jobs[id]
            if j["conclusion"] in ("failure", "timed_out")
        ]
        return {"databaseId": id, "checkSuite": {"checkRuns": {"nodes": checks}}}

    def state(self, number: int) -> dict[str, Any]:
        return {
            "state": "OPEN",
            "headRefOid": self.runs[0]["head_sha"],
            "isInMergeQueue": number in self.queued,
            "labels": {"nodes": []},
            "timelineItems": {"nodes": []},
            **self.pull,
        }

    @property
    def paths(self) -> list[str]:
        return [c[0].removeprefix(f"repos/{REPO}/actions/") for c in self.calls]

    @property
    def reruns(self) -> list[str]:
        return [p for p in self.paths if "/rerun" in p]


def lines(rows: list[dict[str, Any]]) -> str:
    """The JSON lines that jq prints, which leave non-ASCII characters raw."""
    return "".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows)


class TestSweep:
    """Tests a sweep against a fake API."""

    def test_should_rerun_the_failed_jobs_of_an_outage_run(self) -> None:
        api = FakeAPI(run(1))
        assert sweep(api, REPO, [pull(7)], NOW) == ([1], [])
        assert api.reruns == ["runs/1/rerun-failed-jobs"]

    def test_should_rerun_the_whole_run_when_a_job_never_ran(self) -> None:
        api = FakeAPI(run(1))
        api.jobs[1] = NO_RUNNER
        assert sweep(api, REPO, [pull(7)], NOW) == ([1], [])
        assert api.reruns == ["runs/1/rerun"]

    def test_should_read_no_jobs_of_a_real_failure(self) -> None:
        api = FakeAPI(run(1))
        api.jobs[1] = REAL
        assert sweep(api, REPO, [pull(7)], NOW) == ([], [])
        assert api.paths == [
            "runs?status=failure&created=>=2026-12-18T14:30:00Z&per_page=100",
            "graphql",
        ]

    def test_should_send_one_request_without_a_failed_run_of_a_pull(self) -> None:
        api = FakeAPI(run(1))
        assert sweep(api, REPO, [], NOW) == ([], [])
        assert len(api.calls) == 1

    def test_should_read_the_jobs_of_a_run_without_a_check_suite(self) -> None:
        api = FakeAPI(run(1))
        api.suites = False
        assert sweep(api, REPO, [pull(7)], NOW) == ([1], [])

    def test_should_wait_while_the_outage_goes_on(self) -> None:
        """Should stop the reads at the last run to fail."""
        late = run(2, workflow="codeql.yaml", updated_at="2026-12-18T20:20:01Z")
        api = FakeAPI(late, run(1))
        api.jobs[2] = CUT[:1]
        assert sweep(api, REPO, [pull(7)], NOW) == ([], [])
        assert [p for p in api.paths if "/jobs?" in p] == ["runs/2/jobs?per_page=100"]

    @pytest.mark.parametrize("path", ["runs/2/jobs", "jobs/2/logs"])
    @pytest.mark.parametrize("status", [1, TEMPFAIL])
    def test_should_wait_when_the_last_run_cannot_be_read(
        self, path: str, status: int
    ) -> None:
        late = run(2, workflow="codeql.yaml", updated_at="2026-12-18T20:28:00Z")
        api = FakeAPI(late, run(1))
        api.jobs[2] = [job("Changes", "failure", CHECKOUT, id=2)]
        api.errors = {path: status}
        reran, _ = sweep(api, REPO, [pull(7)], NOW)
        assert reran == []
        assert api.reruns == []

    def test_should_stop_at_a_github_fault_on_an_older_run(self) -> None:
        late = run(2, workflow="codeql.yaml", updated_at="2026-12-18T20:10:00Z")
        api = FakeAPI(late, run(1))
        api.jobs[2] = CUT[:1]
        api.errors = {"runs/2/jobs": TEMPFAIL}
        assert sweep(api, REPO, [pull(7)], NOW) == ([], [])
        assert api.reruns == []

    @pytest.mark.parametrize(
        ("other", "what"),
        [("skipped", "rerun"), ("success", "rerun-failed-jobs")],
    )
    def test_should_rerun_a_relay_without_a_runner(self, other: str, what: str) -> None:
        api = FakeAPI(run(1, workflow="relay.pull-request.yaml"))
        api.jobs[1] = [
            job("Relay review request", other),
            job("Relay pull request", None),
        ]
        assert sweep(api, REPO, [pull(7)], NOW) == ([1], [])
        assert api.reruns == [f"runs/1/{what}"]

    def test_should_not_repeat_the_relay_jobs_that_passed(self) -> None:
        api = FakeAPI(run(1, workflow="relay.pull-request.yaml"))
        api.jobs[1] = [
            job("Relay review request", "success"),
            job("Relay pull request", "failure", CHECKOUT),
            {**job("Recheck child rules", "cancelled"), "runner_id": None},
        ]
        assert sweep(api, REPO, [pull(7)], NOW) == ([1], [])
        assert api.reruns == ["runs/1/rerun-failed-jobs"]

    def test_should_not_wait_for_a_real_failure(self) -> None:
        late = run(2, workflow="codeql.yaml", updated_at="2026-12-18T20:29:00Z")
        api = FakeAPI(late, run(1))
        api.jobs[2] = REAL
        assert sweep(api, REPO, [pull(7)], NOW) == ([1], [])

    def test_should_rerun_the_oldest_event_first(self) -> None:
        relay = job("Relay review", "failure", CHECKOUT)
        runs = [
            run(2, workflow="relay.review.yaml", updated_at="2026-12-18T20:01:00Z"),
            run(1, workflow="relay.review.yaml"),
        ]
        api = FakeAPI(*runs)
        api.jobs = {1: [relay], 2: [relay]}
        assert sweep(api, REPO, [pull(7)], NOW) == ([1, 2], [])

    @pytest.mark.parametrize(
        "changed",
        [
            {"state": "CLOSED"},
            {"headRefOid": "moved"},
            {"isInMergeQueue": True},
            {"labels": {"nodes": [{"name": "hold"}]}},
            {
                "timelineItems": {
                    "nodes": [{"reason": "manual", "actor": {"__typename": "User"}}]
                }
            },
        ],
    )
    def test_should_leave_a_pull_request_that_changed(
        self, changed: dict[str, Any]
    ) -> None:
        api = FakeAPI(run(1))
        api.pull = changed
        assert sweep(api, REPO, [pull(7)], NOW) == ([], [])
        assert api.reruns == []

    @pytest.mark.parametrize(
        "event",
        [
            {},
            {"reason": "failed_checks", "actor": {"__typename": "User"}},
            {"reason": "manual", "actor": {"__typename": "Bot"}},
            {"reason": "manual", "actor": None},
        ],
    )
    def test_should_rerun_after_a_queue_event_of_no_person(
        self, event: dict[str, Any]
    ) -> None:
        api = FakeAPI(run(1))
        api.pull = {"timelineItems": {"nodes": [event]}}
        assert sweep(api, REPO, [pull(7)], NOW) == ([1], [])

    def test_should_rerun_a_dispatch_on_any_head(self) -> None:
        api = FakeAPI(run(1, workflow="merge.auto.yaml", title="Merge - Auto #7"))
        api.jobs[1] = [job("Set auto-merge", "failure", "Turn auto-merge on or off")]
        api.log = log_of("api_503")
        api.pull = {"headRefOid": "other"}
        assert sweep(api, REPO, [pull(7)], NOW) == ([1], [])
        assert not any("head_sha=" in p for p in api.paths)

    def test_should_not_rerun_a_run_that_is_not_the_newest_of_its_head(self) -> None:
        api = FakeAPI(run(1))
        api.newest["ci.yaml"] = 2
        assert sweep(api, REPO, [pull(7)], NOW) == ([], [])
        assert api.reruns == []

    def test_should_not_rerun_when_one_pull_request_of_the_head_is_queued(self) -> None:
        api = FakeAPI(run(1))
        api.queued = {8}
        assert sweep(api, REPO, [pull(7), pull(8)], NOW) == ([], [])

    def test_should_read_a_job_name_with_line_separators(self) -> None:
        api = FakeAPI(run(1))
        api.jobs[1] = [*CUT, job("Lint\u2028one\u2029two", "success")]
        assert sweep(api, REPO, [pull(7)], NOW) == ([1], [])

    def test_should_not_rerun_a_job_without_a_log(self) -> None:
        api = FakeAPI(run(1))
        api.errors = {"/logs$": 1}
        assert sweep(api, REPO, [pull(7)], NOW) == ([], [])
        assert api.reruns == []

    @pytest.mark.parametrize("path", ["runs/1/rerun", "runs/1/jobs"])
    def test_should_continue_after_a_failed_request(self, path: str) -> None:
        api = FakeAPI(run(2, workflow="codeql.yaml"), run(1))
        api.jobs[2] = CUT[:1]
        api.errors = {path: 1}
        assert sweep(api, REPO, [pull(7)], NOW) == ([2], [1])

    @pytest.mark.parametrize("path", ["runs/1/rerun", "jobs/1/logs", "status=failure"])
    def test_should_leave_a_github_fault_to_the_next_sweep(
        self, path: str, capsys: pytest.CaptureFixture[str]
    ) -> None:
        api = FakeAPI(run(1))
        api.errors = {path: TEMPFAIL}
        assert sweep(api, REPO, [pull(7)], NOW) == ([], [])
        assert "::warning::" in capsys.readouterr().out

    def test_should_fail_when_the_list_fails(self) -> None:
        api = FakeAPI(run(1))
        api.errors = {"status=failure": 1}
        with pytest.raises(subprocess.CalledProcessError):
            sweep(api, REPO, [pull(7)], NOW)


class TestWorkflows:
    """Tests that the names in the script match the workflows."""

    def load(self, name: str) -> dict[Any, Any]:
        path = Path(__file__).resolve().parents[2] / "workflows" / name
        workflow: dict[Any, Any] = yaml.safe_load(path.read_text())
        return workflow

    @pytest.mark.parametrize("name", WORKFLOWS)
    def test_should_know_the_event_and_the_cancellation(self, name: str) -> None:
        workflow = self.load(name)
        # YAML 1.1 reads the key `on` as true.
        assert WORKFLOWS[name].event in workflow[True]
        cancels = str(workflow.get("concurrency", {}).get("cancel-in-progress", False))
        assert WORKFLOWS[name].cancels == (cancels != "False")

    @pytest.mark.parametrize(
        "name", [n for n, w in WORKFLOWS.items() if w.event == DISPATCH]
    )
    def test_should_name_the_pull_request_in_the_title_of_a_dispatch(
        self, name: str
    ) -> None:
        title = self.load(name)["run-name"]
        assert re.search(r" #(\$\{\{ inputs\.pr \}\}$|\{0\}', inputs\.pr\))", title)

    def test_should_match_each_step_name_to_a_step(self) -> None:
        steps = [
            step.get("name", "")
            for name in WORKFLOWS
            for job in self.load(name)["jobs"].values()
            for step in job.get("steps", [])
        ]
        assert {rerun_outage.NEEDS_STEP, *rerun_outage._NOT_AGAIN} <= set(steps)
        for pattern in rerun_outage._API_STEP.pattern.split("|"):
            assert any(re.match(pattern, step) for step in steps), pattern


class TestMain:
    """Tests the command line."""

    @pytest.fixture
    def api(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> FakeAPI:
        api = FakeAPI(run(1))
        monkeypatch.setattr(gh, "api", api)
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        (tmp_path / "pulls.json").write_text(json.dumps([pull(7)]))
        return api

    def test_should_sweep_the_pull_requests_of_the_file(
        self, api: FakeAPI, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        main(["rerun_outage.py", str(tmp_path / "pulls.json")])
        assert api.reruns == ["runs/1/rerun-failed-jobs"]
        assert capsys.readouterr().out == "Reran ci.yaml run 1 of #7\n"

    def test_should_exit_with_an_error_after_a_failed_request(
        self, api: FakeAPI, tmp_path: Path
    ) -> None:
        api.errors = {"/rerun": 1}
        with pytest.raises(SystemExit) as e:
            main(["rerun_outage.py", str(tmp_path / "pulls.json")])
        assert e.value.code == 1
