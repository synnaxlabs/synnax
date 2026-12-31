#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import hashlib
import json
import re
import subprocess
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any

import pytest
import yaml

import triage_failures
from failure_log import FailedTest
from triage_failures import (
    HITL_LAST_HOUR,
    HOLD_TTL,
    MAX_TESTS,
    MAX_TRIES,
    MAX_WINDOW,
    NIGHTLY_CREATED,
    RATE,
    Result,
    Sweep,
    digest,
    failed_jobs,
    holds,
    posted,
    record,
    repeats,
    report,
    summary,
    sweep,
    unread,
    watched,
    window,
)

ROOT = Path(__file__).resolve().parents[3]
FLAKES = json.loads((ROOT / ".github" / "flakes.json").read_text())
FIXTURES = Path(__file__).resolve().parent / "fixtures" / "failure_log"
REPO = "synnaxlabs/synnax"
URL = f"https://github.com/{REPO}"
SINCE = datetime.fromisoformat("2026-12-09T15:00:00+00:00")
UNTIL = SINCE + timedelta(minutes=30)
QUEUE = "gh-readonly-queue/main/pr-10735-39bcfc903e943677ac9038f32a44c3d96e23a07f"
LOST = "The self-hosted runner: bot-3 lost communication with the server."
BAZEL = "//driver/modbus/device:device_test                FAILED in 7.1s\n"
GINKGO = "[FAILED] Expected &lt;float64&gt;: 1 to be zero-valued"
LOCATOR = (
    "ERROR: Locator.wait_for: InvalidSelectorError: Error while parsing selector"
    " 'option[name=/^Radians/s$/i]' - unexpected symbol \"$\" at position 23 during"
    " parsing…"
)
SUPPORT_WINDOW = (
    "##[group]Run scripts/check_declarations_ts.sh --window\n"
    "##[endgroup]\n"
    "The check uses TypeScript 5.8.3: change versions to 5.9.3\n"
    "##[error]Process completed with exit code 1.\n"
    "Post job cleanup.\n"
)
STEP_TIMEOUT = (
    "Running the tests\n"
    "##[error]The action 'Test in WebKit' has timed out after 25 minutes.\n"
    "##[error]Process completed with exit code 1.\n"
)


def fixture(name: str) -> str:
    return (FIXTURES / f"{name}.txt").read_text()


def run(id: int = 1, **fields: Any) -> dict[str, Any]:
    return {
        "id": id,
        "name": "CI",
        "path": ".github/workflows/ci.yaml",
        "event": "merge_group",
        "status": "completed",
        "conclusion": "cancelled",
        "run_attempt": 1,
        "head_branch": QUEUE,
        "head_sha": "39bcfc9",
        "created_at": "2026-12-09T14:50:00Z",
        "updated_at": "2026-12-09T15:10:00Z",
        "html_url": f"{URL}/actions/runs/{id}",
        "workflow_id": 7,
        "display_title": "Merge group",
        **fields,
    }


def push(id: int = 1, **fields: Any) -> dict[str, Any]:
    """Returns a failed run of a push to main."""
    return run(id, event="push", conclusion="failure", head_branch="main", **fields)


def nightly(id: int = 1, **fields: Any) -> dict[str, Any]:
    """Returns a failed scheduled Nightly run."""
    return run(
        id,
        **{
            "path": ".github/workflows/nightly.yaml",
            "event": "schedule",
            "conclusion": "failure",
            "head_branch": "main",
            **fields,
        },
    )


def dispatched(id: int = 1, **fields: Any) -> dict[str, Any]:
    """Returns a failed Nightly run that a person started on main."""
    return run(
        id,
        **{
            "name": "Nightly",
            "path": ".github/workflows/nightly.yaml",
            "event": "workflow_dispatch",
            "conclusion": "failure",
            "head_branch": "main",
            **fields,
        },
    )


def hitl(id: int = 1, **fields: Any) -> dict[str, Any]:
    """Returns a failed scheduled Test - HITL run."""
    return run(
        id,
        **{
            "name": "Test - HITL",
            "path": ".github/workflows/test.hitl.yaml",
            "event": "schedule",
            "conclusion": "failure",
            "head_branch": "main",
            "display_title": "Test - HITL",
            **fields,
        },
    )


def merge_auto(id: int = 1, **fields: Any) -> dict[str, Any]:
    """Returns a failed Merge - Auto run."""
    return run(
        id,
        **{
            "name": "Merge - Auto",
            "path": ".github/workflows/merge.auto.yaml",
            "event": "workflow_dispatch",
            "conclusion": "failure",
            "head_branch": "main",
            "display_title": f"Merge - Auto #{12540 + id}",
            **fields,
        },
    )


def job(
    id: int, name: str, conclusion: str = "failure", runner: int = 9
) -> dict[str, Any]:
    return {
        "id": id,
        "name": name,
        "conclusion": conclusion,
        "runner_id": runner,
        "html_url": f"{URL}/actions/runs/1/job/{id}",
    }


def comment(body: str, at: datetime = SINCE) -> dict[str, Any]:
    return {"created_at": at.isoformat(), "body": body}


def lines(*rows: dict[str, Any]) -> str:
    return "".join(json.dumps(r) + "\n" for r in rows)


class Api:
    """Answers `gh api` calls from routes: a pattern of the path and its output, or an
    exception to raise. It keeps the calls."""

    def __init__(self, routes: dict[str, str | Exception]) -> None:
        self.routes = routes
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args)
        for pattern, out in self.routes.items():
            if re.search(pattern, args[0]):
                if isinstance(out, Exception):
                    raise out
                return out
        raise AssertionError(f"unexpected request {args}")

    def posted(self, pattern: str) -> list[tuple[str, ...]]:
        return [c for c in self.calls if "POST" in c and re.search(pattern, c[0])]


MISSING = subprocess.CalledProcessError(1, "gh")
DISPATCHED = r"workflows/nightly\.yaml/runs\?event=workflow_dispatch&branch=main&"
HITL = r"workflows/test\.hitl\.yaml/runs\?event=schedule&"
HITL_DISPATCHED = (
    r"workflows/test\.hitl\.yaml/runs\?event=workflow_dispatch&branch=main&"
)
MERGE_AUTO = r"workflows/merge\.auto\.yaml/runs\?event=workflow_dispatch&branch=main&"
EMPTY = {
    r"issues\?labels=flake": "",
    r"^search/issues": "",
    r"rerun-failed-jobs$": "",
    r"annotations\?": "",
    r"compare/main\.\.\.39bcfc9$": "",
}


def api(
    runs: list[dict[str, Any]], jobs: list[dict[str, Any]], log: str, **more: Any
) -> Api:
    routes: dict[str, str | Exception] = {
        r"workflows/ci\.yaml/runs\?event=merge_group": lines(*runs),
        r"workflows/nightly\.yaml/runs\?event=schedule": "",
        DISPATCHED: "",
        r"actions/runs\?event=push": "",
        HITL: "",
        HITL_DISPATCHED: "",
        MERGE_AUTO: "",
        r"runs/1/jobs": lines(*jobs),
        r"jobs/\d+/logs$": log,
        **EMPTY,
        **more,
    }
    return Api(routes)


def run_sweep(fake: Api, dry_run: bool = False) -> tuple[Sweep, Result]:
    sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=dry_run)
    return sweeper, sweep(sweeper, SINCE, UNTIL)


def slack(result: Result) -> str | None:
    post = digest(result, URL)
    return post.text if post else None


class TestWindow:
    def test_should_start_at_the_last_successful_sweep(self) -> None:
        fake = Api(
            {
                r"runs/42$": "2026-12-09T15:30:00Z",
                r"report\.ci-failures\.yaml/runs\?status": "2026-12-09T15:00:00Z",
            }
        )
        assert window(fake, REPO, 42) == (SINCE, UNTIL)

    def test_should_look_back_30_minutes_on_the_first_sweep(self) -> None:
        fake = Api({r"runs/42$": "2026-12-09T15:30:00Z", r"report\.": ""})
        assert window(fake, REPO, 42) == (SINCE, UNTIL)

    def test_should_look_back_at_most_6_hours(self) -> None:
        fake = Api(
            {r"runs/42$": "2026-12-09T15:30:00Z", r"report\.": "2026-12-01T00:00:00Z"}
        )
        assert window(fake, REPO, 42)[0] == UNTIL - timedelta(hours=6)


class TestUnread:
    def test_should_read_the_annotation_of_the_last_sweep(self) -> None:
        fake = Api(
            {
                r"report\.ci-failures\.yaml/runs\?status": "40\n",
                r"runs/40/jobs": "7\n",
                r"check-runs/7/annotations": '{"3": 1, "4": 2}\n',
            }
        )
        assert unread(fake, REPO) == {3: 1, 4: 2}

    def test_should_find_none_before_the_first_sweep(self) -> None:
        assert unread(Api({r"report\.": ""}), REPO) == {}

    def test_should_read_the_held_tests_of_the_last_sweep(self) -> None:
        held = {"a > b": {"prs": [10735], "since": SINCE.isoformat()}}
        fake = Api(
            {
                r"report\.ci-failures\.yaml/runs\?status": "40\n",
                r"runs/40/jobs": "7\n",
                r"check-runs/7/annotations": json.dumps(held) + "\n",
            }
        )
        assert holds(fake, REPO) == held


class TestWatched:
    def test_should_keep_a_cancelled_merge_queue_run_in_the_window(self) -> None:
        assert watched(run(), SINCE, UNTIL)

    def test_should_drop_a_run_that_ended_after_the_window(self) -> None:
        assert not watched(run(updated_at="2026-12-09T15:30:00Z"), SINCE, UNTIL)

    @pytest.mark.parametrize(
        ("cancelled", "kept"),
        [
            pytest.param(nightly(), True, id="scheduled-nightly"),
            pytest.param(dispatched(), True, id="dispatched-nightly"),
            pytest.param(dispatched(head_branch="sy-1-fix"), False, id="branch"),
            pytest.param(hitl(), True, id="scheduled-hitl"),
            pytest.param(hitl(event="workflow_dispatch"), True, id="dispatched-hitl"),
            pytest.param(
                nightly(path=".github/workflows/codeql.yaml"),
                False,
                id="scheduled-codeql",
            ),
            pytest.param(push(), False, id="push"),
            pytest.param(merge_auto(), False, id="merge-auto"),
        ],
    )
    def test_should_keep_a_cancelled_run_only_of_nightly_and_hitl_on_main(
        self, cancelled: dict[str, Any], kept: bool
    ) -> None:
        cancelled = {**cancelled, "conclusion": "cancelled"}
        assert watched(cancelled, SINCE, UNTIL) == kept

    def test_should_keep_a_startup_failure(self) -> None:
        assert watched(
            run(event="schedule", conclusion="startup_failure"), SINCE, UNTIL
        )

    def test_should_drop_an_agent_workflow(self) -> None:
        agent = run(
            event="push",
            conclusion="failure",
            path=".github/workflows/agent.shepherd.yaml",
        )
        assert not watched(agent, SINCE, UNTIL)

    @pytest.mark.parametrize(
        ("workflow", "kept"),
        [
            ("merge.auto.yaml", True),
            ("merge.hold.yaml", False),
            ("merge.rerun.yaml", False),
            ("merge.update.yaml", False),
        ],
    )
    def test_should_keep_only_merge_auto_of_the_merge_workflows(
        self, workflow: str, kept: bool
    ) -> None:
        failed = merge_auto(path=f".github/workflows/{workflow}")
        assert watched(failed, SINCE, UNTIL) == kept


class TestFailedJobs:
    def test_should_skip_the_gate_jobs(self) -> None:
        jobs = [job(1, "OK"), job(2, "Wake the shepherd"), job(3, "CI / OK")]
        assert failed_jobs(run(conclusion="failure", event="schedule"), jobs) == []

    def test_should_skip_jobs_cancelled_after_a_failed_job(self) -> None:
        jobs = [job(1, "console / Test", "cancelled"), job(2, "core / Test")]
        assert [j["id"] for j in failed_jobs(run(), jobs)] == [2]

    def test_should_keep_a_nightly_job_that_reached_its_timeout(self) -> None:
        nightly = run(event="schedule", conclusion="failure")
        jobs = [job(1, "core / Test", "cancelled"), job(2, "x", "cancelled", runner=0)]
        assert [j["id"] for j in failed_jobs(nightly, jobs)] == [1]


class TestSweep:
    def test_should_rerun_a_merge_group_that_only_lost_a_runner(self) -> None:
        fake = api(
            [run()],
            [job(5, "core / Test (ubuntu-latest, 1/3)")],
            "",
            **{r"annotations\?": LOST, r"git/ref/heads/gh-readonly-queue": "{}"},
        )
        _, result = run_sweep(fake)
        assert [f.category for f in result.failures] == ["infra"]
        assert result.reruns == {1: "rerun"}
        assert len(fake.posted(r"runs/1/rerun-failed-jobs$")) == 1
        assert digest(result, URL) is None

    def test_should_not_rerun_when_the_merge_group_is_gone(self) -> None:
        fake = api(
            [run()],
            [job(5, "core / Test")],
            fixture("disk_full"),
            **{r"git/ref/heads/": MISSING},
        )
        _, result = run_sweep(fake)
        assert result.reruns == {
            1: "not rerun: the group left the queue; requeue #10735 if it left"
        }
        assert fake.posted("rerun") == []
        assert digest(result, URL) is None
        assert "requeue #10735" in summary(result)

    def test_should_not_rerun_a_second_attempt(self) -> None:
        fake = api([run(run_attempt=2)], [job(5, "core / Test")], fixture("disk_full"))
        _, result = run_sweep(fake)
        assert result.reruns == {1: "not rerun: it was rerun before"}

    def test_should_not_rerun_an_old_nightly(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        fake = api(
            [],
            [job(5, "Build (windows-build-bot)")],
            fixture("action_timeout"),
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly),
                r"workflows/7/runs\?branch=main&event=schedule": "99\n",
            },
        )
        _, result = run_sweep(fake)
        assert result.reruns == {1: "not rerun: a newer run exists"}

    def test_should_skip_a_job_that_failed_on_its_own_pull_request(self) -> None:
        name = "console / Test (ubuntu-latest, 2/5)"
        fake = api(
            [run()],
            [job(5, name)],
            fixture("vitest"),
            **{
                r"pulls/10735$": "abc\n",
                r"ci\.yaml/runs\?head_sha=abc": "2\n",
                r"runs/2/jobs": lines(job(8, name)),
            },
        )
        _, result = run_sweep(fake)
        assert [(f.category, f.note) for f in result.failures] == [
            ("own", "also failed on #10735")
        ]
        assert fake.posted("issues") == []
        assert digest(result, URL) is None

    def test_should_note_a_queue_only_job_of_one_pull_request(self) -> None:
        fake = api(
            [run()],
            [job(5, "Integration / Test (ubuntu) / console-2")],
            fixture("integration"),
            **{
                r"pulls/10735$": "abc\n",
                r"ci\.yaml/runs\?head_sha=abc": "2\n",
                r"runs/2/jobs": lines(job(8, "console / Test", "success")),
            },
        )
        _, result = run_sweep(fake)
        assert [(f.category, f.issue, f.note) for f in result.failures] == [
            (
                "new",
                None,
                "no issue yet: each merge group that failed it holds #10735, and its CI"
                " does not run this job",
            )
        ]

    def test_should_count_the_pull_requests_that_the_issue_links(self) -> None:
        key = "integration task/ni_counter_read_forms"
        issue = {
            "number": 12,
            "body": f"<!-- flake-key: {key} -->\n`gh-readonly-queue/main/pr-10600-a`",
        }
        fake = api(
            [run()],
            [job(5, "Integration / Test (ubuntu) / console-2")],
            fixture("integration"),
            **{
                r"issues\?labels=flake": lines(issue),
                r"pulls/10735$": "abc\n",
                r"ci\.yaml/runs\?head_sha=abc": "\n",
                r"issues/12/comments": "",
            },
        )
        _, result = run_sweep(fake)
        assert [(f.category, f.note) for f in result.failures] == [
            ("known", "issue #12")
        ]

    def test_should_count_a_merge_group_job_that_timed_out(self) -> None:
        jobs = [
            {**job(5, "core / Test", "cancelled"), "completed_at": "15:05"},
            {**job(6, "console / Test", "cancelled"), "completed_at": "15:01"},
        ]
        timeout = "The job has exceeded the maximum execution time of 30m0s"
        fake = api([run()], jobs, "", **{r"annotations\?": timeout, r"git/ref/": "{}"})
        _, result = run_sweep(fake)
        assert [(f.job["id"], f.category) for f in result.failures] == [(6, "infra")]
        assert result.reruns == {1: "rerun"}

    def test_should_drop_a_merge_group_job_that_fail_fast_cancelled(self) -> None:
        jobs = [{**job(5, "core / Test", "cancelled"), "completed_at": "15:05"}]
        fake = api([run()], jobs, "##[error]The operation was canceled.")
        _, result = run_sweep(fake)
        assert result.failures == []

    def test_should_not_comment_again_on_a_job_that_its_issue_links(self) -> None:
        key = "integration task/ni_counter_read_forms"
        issue = {"number": 12, "body": f"<!-- flake-key: {key} -->\nOld."}
        fake = api(
            [run()],
            [job(5, "Integration / Test (ubuntu) / driver")],
            fixture("integration"),
            **{
                r"issues\?labels=flake": lines(issue),
                r"pulls/10735$": "abc\n",
                r"ci\.yaml/runs\?head_sha=abc": "\n",
                r"issues/12/comments": lines(
                    comment(
                        f"Failed again. [job]({URL}/actions/runs/1/job/5)",
                        SINCE - timedelta(minutes=20),
                    )
                ),
            },
        )
        _, result = run_sweep(fake)
        assert [f.seen for f in result.failures] == [True]
        assert fake.posted("issues") == []
        assert digest(result, URL) is None

    def test_should_drop_a_job_whose_group_left_the_queue(self) -> None:
        fake = api(
            [run()], [job(5, "Integration / Wait for turn")], fixture("wait_for_turn")
        )
        _, result = run_sweep(fake)
        assert result.failures == []
        assert result.reruns == {}

    def test_should_file_one_issue_for_a_new_test(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        jobs = [
            job(5, "Cesium / Test (windows-latest)"),
            job(6, "Cesium / Test (macos)"),
        ]
        fake = api(
            [],
            jobs,
            fixture("ginkgo"),
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly),
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
                r"issues/77/comments$": "{}",
            },
        )
        sweeper, result = run_sweep(fake)
        key = (
            "cesium/internal/segment/read_test.go: Reader osFS Should read with no"
            " allocation"
        )
        assert [(f.category, f.issue) for f in result.failures] == [
            ("new", 77),
            ("new", 77),
        ]
        [create] = fake.posted(r"issues$")
        assert f"title=Flaky test: {key}" in create
        assert "labels[]=flake" in create
        body = next(a for a in create if a.startswith("body="))
        assert f"<!-- flake-key: {key} -->" in body
        assert "Should read with no allocation" in body
        assert len(fake.posted(r"issues/77/comments$")) == 1
        assert sweeper.touched == [
            {"number": 77, "key": key, "new": True},
            {"number": 77, "key": key, "new": False},
        ]
        text = slack(result)
        assert text is not None
        assert (
            text
            == f"*CI failures*\n• `{key}`: 2 failures, <{URL}/actions/runs/1/job/5|job>"
            f". Error: `{GINKGO}`"
        )

    def test_should_put_the_error_of_the_test_in_its_issue(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        fake = api(
            [],
            [job(5, "Integration / Test (ubuntu) / console-4")],
            fixture("integration_steps"),
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly),
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
            },
        )
        run_sweep(fake)
        bodies = [
            next(a for a in c if a.startswith("body=")) for c in fake.posted(r"issues$")
        ]
        assert len(bodies) == 2
        assert "multi_edit > EXCEPTION: Locator expected" in bodies[0]
        assert "AssertionError: Expected one edge" in bodies[1]
        assert all("Uploaded bytes" not in b for b in bodies)

    def test_should_keep_the_start_of_a_long_error(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        log = "\n".join(
            [
                "test_read: AssertionError: wrong value",
                *[f"call log {i}: " + "x" * 200 for i in range(50)],
                "FAILED tests/test_a.py::test_read - AssertionError: wrong value",
            ]
        )
        fake = api(
            [],
            [job(5, "Python / Test (ubuntu)")],
            log,
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly),
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
            },
        )
        run_sweep(fake)
        (call,) = fake.posted(r"issues$")
        body = next(a for a in call if a.startswith("body="))
        assert "test_read: AssertionError: wrong value" in body
        assert "call log 40" not in body

    def test_should_comment_on_the_open_issue_of_a_known_flake(self) -> None:
        key = "integration task/ni_counter_read_forms"
        issue = {"number": 12, "body": f"<!-- flake-key: {key} -->\nOld."}
        fake = api(
            [run()],
            [job(5, "Integration / Test (ubuntu) / driver")],
            fixture("integration"),
            **{
                r"issues\?labels=flake": lines(issue),
                r"pulls/10735$": "abc\n",
                r"ci\.yaml/runs\?head_sha=abc": "\n",
                r"issues/12/comments": "",
            },
        )
        _, result = run_sweep(fake)
        assert [(f.category, f.note, f.issue) for f in result.failures] == [
            (
                "known",
                "issue #12; only #10735's merge groups failed it so far, and its CI"
                " does not run this job",
                12,
            )
        ]
        assert fake.posted(r"issues$") == []

    def test_should_call_a_test_in_the_flake_list_known(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        fake = api(
            [],
            [job(5, "driver / Test")],
            BAZEL,
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly),
                r"^search/issues": lines({"number": 8964, "title": "Fix device_test"}),
                r"^repos/synnaxlabs/synnax/issues$": "78\n",
            },
        )
        _, result = run_sweep(fake)
        [failure] = result.failures
        assert failure.category == "known"
        assert failure.note.startswith("fix open in #8964; fixed 4 times before (#4046")

    def test_should_file_no_issues_when_many_tests_failed(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        fake = api(
            [],
            [job(5, "TypeScript client / Test")],
            fixture("vitest_many"),
            **{r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly)},
        )
        _, result = run_sweep(fake)
        assert [(f.category, f.note) for f in result.failures] == [
            ("new", f"{MAX_TESTS + 3} tests failed")
        ]
        assert fake.posted("issues") == []

    def test_should_report_a_startup_failure(self) -> None:
        nightly = run(event="schedule", conclusion="startup_failure", name="Nightly")
        fake = api(
            [],
            [],
            "",
            **{r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly)},
        )
        _, result = run_sweep(fake)
        assert [(f.category, f.what()) for f in result.failures] == [
            ("new", "startup failure")
        ]

    def test_should_change_nothing_in_a_dry_run(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        fake = api(
            [],
            [job(5, "Cesium / Test")],
            fixture("ginkgo"),
            **{r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly)},
        )
        run_sweep(fake, dry_run=True)
        assert [c for c in fake.calls if "POST" in c] == []

    def test_should_go_on_after_a_failed_request(self) -> None:
        fake = api([run(1), run(3)], [job(5, "core / Test")], fixture("disk_full"))
        fake.routes = {r"runs/3/jobs": MISSING, r"git/ref": "{}", **fake.routes}
        _, result = run_sweep(fake)
        assert [r["id"] for r in result.errors] == [3]
        assert result.reruns == {1: "rerun"}
        assert digest(result, URL) is None
        assert result.unread == {3: 1}
        assert (
            f"| error | [CI]({URL}/actions/runs/3) | not read | try 1 of 3; the next"
            " sweep tries again |"
        ) in summary(result)

    def test_should_skip_a_job_of_an_earlier_attempt(self) -> None:
        nightly = run(
            event="schedule", conclusion="failure", head_branch="main", run_attempt=2
        )
        read = (SINCE - timedelta(minutes=10)).isoformat()
        unread = (SINCE + timedelta(minutes=5)).isoformat()
        jobs = [
            {**job(5, "Cesium / Test"), "run_attempt": 1, "completed_at": read},
            {**job(6, "driver / Test"), "run_attempt": 2},
            {**job(7, "core / Test"), "run_attempt": 1, "completed_at": unread},
        ]
        fake = api(
            [],
            jobs,
            fixture("ginkgo"),
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly),
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
                r"issues/77/comments$": "{}",
            },
        )
        _, result = run_sweep(fake)
        assert {f.job["id"] for f in result.failures} == {6, 7}

    def test_should_not_post_a_run_whose_write_failed(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        fake = api(
            [],
            [job(5, "Cesium / Test")],
            fixture("ginkgo"),
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly),
                r"^repos/synnaxlabs/synnax/issues$": MISSING,
            },
        )
        _, result = run_sweep(fake)
        assert result.failures == []
        assert result.unread == {1: 1}
        assert digest(result, URL) is None

    def test_should_read_an_unread_run_again(self) -> None:
        old = run(3, updated_at=(SINCE - timedelta(hours=1)).isoformat())
        fake = api([], [job(5, "core / Test")], fixture("disk_full"))
        fake.routes = {
            r"actions/runs/3$": lines(old),
            r"runs/3/jobs": lines(job(5, "core / Test")),
            r"git/ref": "{}",
            **fake.routes,
        }
        sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=False)
        result = sweep(sweeper, SINCE, UNTIL, {3: 1})
        assert result.reruns == {3: "rerun"}
        assert result.errors == []
        assert result.unread == {}

    def test_should_keep_an_earlier_attempt_of_an_unread_run(self) -> None:
        old = run(3, run_attempt=2, updated_at=(SINCE - timedelta(hours=1)).isoformat())
        done = (SINCE - timedelta(hours=2)).isoformat()
        attempt_1 = {**job(5, "core / Test"), "run_attempt": 1, "completed_at": done}
        fake = api([], [], fixture("disk_full"))
        fake.routes = {
            r"actions/runs/3$": lines(old),
            r"runs/3/jobs": lines(attempt_1),
            **fake.routes,
        }
        sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=False)
        result = sweep(sweeper, SINCE, UNTIL, {3: 1})
        assert [f.job["id"] for f in result.failures] == [5]

    def test_should_give_up_on_a_run_after_3_sweeps(self) -> None:
        fake = api([], [], "")
        fake.routes = {r"actions/runs/3$": MISSING, **fake.routes}
        sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=False)
        result = sweep(sweeper, SINCE, UNTIL, {3: 2})
        assert result.unread == {}
        assert [r["id"] for r in result.given_up] == [3]
        assert digest(result, URL) is None
        assert (
            f"| error | [Run]({URL}/actions/runs/3) | not read | given up after 3"
            " sweeps |"
        ) in summary(result)


class TestHold:
    """A test that failed only in a job the pull request's CI does not run."""

    NAME = "Integration / Test (ubuntu) / console-2"
    KEY = "integration task/ni_counter_read_forms"
    OTHER = "gh-readonly-queue/main/pr-10736-f00"

    def sweep(self, *runs: dict[str, Any], **routes: str | Exception) -> Api:
        """Returns a sweep where the job NAME failed in each of runs. Run 2 is the
        newest CI run of each pull request, which has no NAME job."""
        return api(
            [r for r in runs if r["event"] == "merge_group"],
            [job(5, self.NAME)],
            fixture("integration"),
            **{
                r"runs/2/jobs": lines(job(8, "console / Test", "success")),
                **{
                    rf"runs/{r['id']}/jobs": lines(job(r["id"] * 10, self.NAME))
                    for r in runs
                },
                r"actions/runs\?event=push": lines(
                    *(r for r in runs if r["event"] == "push")
                ),
                r"pulls/\d+$": "abc\n",
                r"ci\.yaml/runs\?head_sha=abc": "2\n",
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
                r"issues/77/comments$": "{}",
                **routes,
            },
        )

    def held(self, *prs: int, since: datetime = SINCE) -> dict[str, Any]:
        return {self.KEY: {"prs": list(prs), "since": since.isoformat()}}

    def test_should_file_no_issue_for_one_pull_requests_merge_groups(self) -> None:
        fake = self.sweep(run(1), run(3))
        _, result = run_sweep(fake)
        assert [(f.held, f.issue, f.alert) for f in result.failures] == [
            (True, None, False),
            (True, None, False),
        ]
        assert fake.posted("issues") == []
        assert digest(result, URL) is None
        assert "each merge group that failed it holds #10735" in summary(result)
        assert result.holds == {self.KEY: {"prs": [10735], "since": UNTIL.isoformat()}}

    def test_should_file_when_main_also_failed_it(self) -> None:
        main = run(
            3, event="push", conclusion="failure", head_branch="main", name="Nightly"
        )
        fake = self.sweep(run(1), main)
        _, result = run_sweep(fake)
        assert [(f.held, f.issue) for f in result.failures] == [
            (False, 77),
            (False, 77),
        ]
        assert len(fake.posted(r"issues$")) == 1
        assert len(fake.posted(r"issues/77/comments$")) == 1
        assert "only #10735" not in summary(result)
        assert result.holds == {}

    def test_should_file_when_another_pull_requests_group_failed_it(self) -> None:
        other = run(3, head_branch=self.OTHER, head_sha="f00")
        fake = self.sweep(run(1), other, **{r"compare/main\.\.\.f00$": ""})
        _, result = run_sweep(fake)
        assert [f.held for f in result.failures] == [False, False]
        assert len(fake.posted(r"issues$")) == 1
        assert "only #10735" not in summary(result)

    def test_should_hold_a_group_queued_behind_the_pull_request(self) -> None:
        behind = run(3, head_branch=self.OTHER, head_sha="f00")
        subjects = "SY-1: Break it (#10735)\nSY-2: Other (#10736)\n"
        fake = self.sweep(run(1), behind, **{r"compare/main\.\.\.f00$": subjects})
        _, result = run_sweep(fake)
        assert [f.blamed for f in result.failures] == [(10735,), (10735,)]
        assert fake.posted("issues") == []

    def test_should_file_when_a_merge_group_cannot_be_read(self) -> None:
        behind = run(3, head_branch=self.OTHER, head_sha="f00")
        fake = self.sweep(run(1), behind, **{r"compare/main\.\.\.f00$": MISSING})
        _, result = run_sweep(fake)
        assert [f.held for f in result.failures] == [False, False]
        assert len(fake.posted(r"issues$")) == 1

    def test_should_file_when_an_earlier_sweep_held_another_pull_request(
        self,
    ) -> None:
        fake = self.sweep(run(1))
        sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=False)
        result = sweep(sweeper, SINCE, UNTIL, held=self.held(10736))
        assert [(f.held, f.issue) for f in result.failures] == [(False, 77)]
        assert len(fake.posted(r"issues$")) == 1
        assert result.holds == {}

    def test_should_keep_a_hold_that_an_earlier_sweep_made(self) -> None:
        fake = self.sweep(run(1))
        sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=False)
        result = sweep(sweeper, SINCE, UNTIL, held=self.held(10735))
        assert [f.held for f in result.failures] == [True]
        assert result.holds == self.held(10735)

    def test_should_keep_a_hold_through_a_sweep_with_no_failure(self) -> None:
        fake = self.sweep()
        sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=False)
        result = sweep(sweeper, SINCE, UNTIL, held=self.held(10736))
        assert result.holds == self.held(10736)

    def test_should_forget_a_hold_after_the_ttl(self) -> None:
        fake = self.sweep()
        sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=False)
        old = UNTIL - HOLD_TTL
        result = sweep(sweeper, SINCE, UNTIL, held=self.held(10736, since=old))
        assert result.holds == {}

    def test_should_file_a_job_that_the_pull_requests_ci_runs(self) -> None:
        name = "console / Test (ubuntu-latest, 2/5)"
        fake = api(
            [run()],
            [job(5, name)],
            fixture("vitest"),
            **{
                r"pulls/10735$": "abc\n",
                r"ci\.yaml/runs\?head_sha=abc": "2\n",
                r"runs/2/jobs": lines(job(8, name, "success")),
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
            },
        )
        _, result = run_sweep(fake)
        assert {(f.held, f.issue) for f in result.failures} == {(False, 77)}
        assert len(fake.posted(r"issues$")) == len(result.failures)

    def test_should_comment_on_an_open_issue(self) -> None:
        key = "integration task/ni_counter_read_forms"
        issue = {"number": 12, "body": f"<!-- flake-key: {key} -->\nOld."}
        fake = self.sweep(
            run(1),
            **{
                r"issues\?labels=flake": lines(issue),
                r"issues/12/comments": "",
            },
        )
        _, result = run_sweep(fake)
        assert [(f.held, f.issue) for f in result.failures] == [(False, 12)]
        [again] = fake.posted(r"issues/12/comments$")
        assert any(a.startswith("body=Failed again.") for a in again)
        assert fake.posted(r"issues$") == []


class TestDispatchedNightly:
    """A Nightly that a person started."""

    KEY = (
        "cesium/internal/segment/read_test.go: Reader osFS Should read with no"
        " allocation"
    )

    def test_should_file_and_post_a_failure_on_main(self) -> None:
        fake = api(
            [],
            [job(5, "Cesium / Test (macos)")],
            fixture("ginkgo"),
            **{
                DISPATCHED: lines(dispatched()),
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
            },
        )
        _, result = run_sweep(fake)
        assert [(f.category, f.issue) for f in result.failures] == [("new", 77)]
        [create] = fake.posted(r"issues$")
        assert f"title=Flaky test: {self.KEY}" in create
        assert slack(result) == (
            f"*CI failures*\n• `{self.KEY}`: 1 failure, "
            f"<{URL}/actions/runs/1/job/5|job>. Error: `{GINKGO}`"
        )

    def test_should_comment_on_the_issue_of_a_scheduled_failure(self) -> None:
        fake = api(
            [],
            [job(5, "Cesium / Test (macos)")],
            fixture("ginkgo"),
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly(1)),
                DISPATCHED: lines(dispatched(2)),
                r"runs/2/jobs": lines(job(6, "Cesium / Test (macos)")),
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
                r"issues/77/comments$": "{}",
            },
        )
        run_sweep(fake)
        assert len(fake.posted(r"issues$")) == 1
        assert len(fake.posted(r"issues/77/comments$")) == 1

    def test_should_read_no_other_dispatched_run(self) -> None:
        """Merge - Hold, Merge - Rerun, and Merge - Update stay out."""
        fake = api([], [], "")
        run_sweep(fake)
        reads = [c[0] for c in fake.calls if "workflow_dispatch" in c[0]]
        assert len(reads) == 3
        for source, read in zip(
            (DISPATCHED, HITL_DISPATCHED, MERGE_AUTO), reads, strict=True
        ):
            assert re.search(source, read)

    @pytest.mark.parametrize(
        ("fields", "posts"),
        [
            pytest.param({}, True, id="nightly-on-main"),
            pytest.param({"head_branch": "sy-1-fix"}, False, id="other-branch"),
            pytest.param(
                {"name": "CI", "path": ".github/workflows/ci.yaml"},
                False,
                id="other-workflow",
            ),
        ],
    )
    def test_should_post_only_a_nightly_on_main(
        self, fields: dict[str, Any], posts: bool
    ) -> None:
        fake = api(
            [],
            [job(5, "Cesium / Test (macos)")],
            fixture("ginkgo"),
            **{
                r"actions/runs/1$": lines(dispatched(**fields)),
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
            },
        )
        sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=False)
        assert (slack(sweep(sweeper, SINCE, UNTIL, {1: 1})) is not None) == posts


HITL_JOB = "Test (synnax-server-1)"
HITL_CAUSE = "ERROR: Value of ai_0 was 0.0, expected 5.0 ± 0.1"
STACKED = (
    "GraphQL: Auto-merge is not supported for stacked pull requests."
    " (enablePullRequestAutoMerge)"
)
WORKFLOWS = (
    '##[group]Run .github/scripts/auto_merge.sh "$PR"\n'
    "##[error]The App cannot turn on auto-merge for a pull request that changes a"
    " workflow.\n"
    "##[error]Process completed with exit code 1.\n"
)


class TestHITL:
    """Test - HITL posts each failed case, and the cases that passed on retry."""

    RETRIED = (
        f"• `Test - HITL / {HITL_JOB}` passed on retry: `integration ni/digital_write`"
    )

    def expected(self, failures: int = 1) -> str:
        count = f"{failures} failure{'' if failures == 1 else 's'}"
        return (
            f"*CI failures*\n• `integration ni/analog_read`: {count}, "
            f"<{URL}/actions/runs/1/job/5|job>. Error: `{HITL_CAUSE}`\n{self.RETRIED}"
        )

    @pytest.mark.parametrize(
        ("source", "failed"),
        [
            pytest.param(HITL, hitl(), id="scheduled"),
            pytest.param(
                HITL_DISPATCHED, hitl(event="workflow_dispatch"), id="dispatched"
            ),
        ],
    )
    def test_should_post_each_failed_case_and_the_retried_cases(
        self, source: str, failed: dict[str, Any]
    ) -> None:
        fake = api([], [job(5, HITL_JOB)], fixture("hitl"), **{source: lines(failed)})
        _, result = run_sweep(fake)
        assert [(f.category, f.alert) for f in result.failures] == [("new", True)]
        assert fake.posted(r"issues") == []
        assert slack(result) == self.expected()

    def test_should_post_a_case_with_an_open_issue(self) -> None:
        issue = {
            "number": 12,
            "body": "<!-- flake-key: integration ni/analog_read -->",
            "created_at": SINCE.isoformat(),
        }
        fake = api(
            [],
            [job(5, HITL_JOB)],
            fixture("hitl"),
            **{HITL: lines(hitl()), r"issues\?labels=flake": lines(issue)},
        )
        _, result = run_sweep(fake)
        assert [f.category for f in result.failures] == ["known"]
        assert fake.posted(r"issues") == []
        assert slack(result) == self.expected()

    def test_should_post_the_retried_cases_of_a_job_with_no_failed_case(
        self,
    ) -> None:
        log = (
            "============================================================\n"
            "⚠️ ni/digital_write (29.0s)\n"
            "============================================================\n"
            "TEST EXECUTION SUMMARY\n"
            "##[error]Missing HITL hardware: cRIO. See the job summary.\n"
            "##[error]Process completed with exit code 1.\n"
        )
        fake = api([], [job(5, HITL_JOB)], log, **{HITL: lines(hitl())})
        _, result = run_sweep(fake)
        assert slack(result) == (
            f"*CI failures*\n• `Test - HITL / {HITL_JOB}`: 1 failure, "
            f"<{URL}/actions/runs/1/job/5|job>. Error: `Missing HITL hardware: cRIO."
            f" See the job summary.`\n{self.RETRIED}"
        )

    def test_should_not_rerun_a_run_with_only_infra_faults(self) -> None:
        fake = api(
            [], [job(5, HITL_JOB)], fixture("disk_full"), **{HITL: lines(hitl())}
        )
        _, result = run_sweep(fake)
        assert fake.posted("rerun") == []
        assert result.reruns == {1: "not rerun: the sweep does not rerun this workflow"}
        assert slack(result) == (
            "*CI failures*\n• `Test - HITL` has only infrastructure faults and got no"
            f" rerun: {HITL_JOB}, <{URL}/actions/runs/1|run>"
        )

    def sweep(self, log: str, id: int = 1, **fields: Any) -> Result:
        """Returns a sweep of one failed HITL run id, whose job 5 has log."""
        failed = hitl(id, **fields)
        source = HITL if failed["event"] == "schedule" else HITL_DISPATCHED
        fake = api(
            [],
            [],
            log,
            **{source: lines(failed), rf"runs/{id}/jobs": lines(job(5, HITL_JOB))},
        )
        return run_sweep(fake)[1]

    @staticmethod
    def busy(pid: int) -> str:
        """Returns the log of a run that found the station's hardware in use."""
        return (
            "##[group]Run the hardware check\n"
            "##[error]These programs use the station's hardware: DEWEsoft.exe"
            f" (PID {pid}, session 1). Close them, then run the workflow again.\n"
            "##[error]Process completed with exit code 1.\n"
        )

    @staticmethod
    def loaded(load: float) -> str:
        """Returns the log of a run that found server-2 busy at load."""
        return (
            "##[group]Wait for server-2 to be idle\n"
            "##[error]After 600s, the 1-minute load of server-2 is"
            f" {load} (the limit is 4), and the factory-bench slots held are: 1 3."
            " The factory-bench jobs:\n"
            "##[error]Process completed with exit code 1.\n"
        )

    @staticmethod
    def kept(result: Result) -> dict[str, dict[str, Any]]:
        """Returns the posts that a sweep keeps after it posts the digest of result."""
        post = digest(result, URL)
        assert post is not None
        return record({}, post.sent, UNTIL)

    @pytest.mark.parametrize(
        ("fields", "posts"),
        [
            pytest.param({"created_at": "2026-12-09T06:07:00Z"}, False, id="first"),
            pytest.param({"created_at": "2026-12-09T08:40:00Z"}, False, id="second"),
            pytest.param({"created_at": "2026-12-09T10:07:00Z"}, True, id="last"),
            pytest.param(
                {"created_at": "2026-12-09T06:07:00Z", "event": "workflow_dispatch"},
                True,
                id="dispatched",
            ),
        ],
    )
    def test_should_post_hardware_in_use_only_from_the_last_attempt(
        self, fields: dict[str, Any], posts: bool
    ) -> None:
        result = self.sweep(self.busy(4120), **fields)
        assert [f.category for f in result.failures] == ["new"]
        assert (slack(result) is not None) == posts

    def test_should_not_post_hardware_in_use_again_for_a_new_pid(self) -> None:
        posts = self.kept(self.sweep(self.busy(4120)))
        result = self.sweep(self.busy(5388), event="workflow_dispatch")
        repeats(result, posts, UNTIL + timedelta(hours=2))
        assert digest(result, URL) is None

    @pytest.mark.parametrize(
        ("created_at", "posts"),
        [
            pytest.param("2026-12-09T08:07:00Z", False, id="second"),
            pytest.param("2026-12-09T10:07:00Z", True, id="last"),
        ],
    )
    def test_should_post_a_busy_server_only_from_the_last_attempt(
        self, created_at: str, posts: bool
    ) -> None:
        result = self.sweep(self.loaded(7.5), created_at=created_at)
        assert (slack(result) is not None) == posts

    def test_should_post_the_failed_cases_of_an_attempt_that_left_server_2_busy(
        self,
    ) -> None:
        log = fixture("hitl") + self.loaded(7.5)
        result = self.sweep(log, created_at="2026-12-09T08:07:00Z")
        text = slack(result)
        assert text is not None
        assert "`integration ni/analog_read`" in text

    def test_should_post_more_than_max_tests_cases_of_an_attempt_left_busy(
        self,
    ) -> None:
        summary = "".join(f"❌ ni/case_{i} (1.0s)\n" for i in range(MAX_TESTS + 1))
        log = (
            "##[group]Run the correctness tests\n"
            "##[endgroup]\n"
            "============================================================\n"
            f"{summary}"
            "============================================================\n"
            "TEST EXECUTION SUMMARY\n"
            "##[error]Process completed with exit code 1.\n"
            f"{self.loaded(7.5)}"
        )
        result = self.sweep(log, created_at="2026-12-09T08:07:00Z")
        assert slack(result) is not None

    def test_should_not_post_a_busy_server_again_for_a_new_load(self) -> None:
        posts = self.kept(self.sweep(self.loaded(7.5)))
        result = self.sweep(self.loaded(9.25), event="workflow_dispatch")
        repeats(result, posts, UNTIL + timedelta(hours=2))
        assert digest(result, URL) is None

    def test_should_have_the_last_attempt_at_the_last_hour(self) -> None:
        text = (ROOT / ".github" / "workflows" / "test.hitl.yaml").read_text()
        crons = [s["cron"] for s in yaml.safe_load(text)[True]["schedule"]]
        assert max(int(c.split()[1]) for c in crons) == HITL_LAST_HOUR

    def test_should_post_the_infra_faults_of_one_day_once(self) -> None:
        disk = fixture("disk_full")
        posts = self.kept(self.sweep(disk, created_at="2026-12-09T06:07:00Z"))
        later = self.sweep(disk, 2, created_at="2026-12-09T08:07:00Z")
        repeats(later, posts, UNTIL + timedelta(hours=2))
        assert digest(later, URL) is None
        next_day = self.sweep(disk, 3, created_at="2026-12-10T06:07:00Z")
        repeats(next_day, posts, UNTIL + timedelta(hours=16))
        assert slack(next_day) is not None


class TestMergeAuto:
    """Merge - Auto posts the job and its first error, one line per error."""

    JOB = "Set auto-merge"

    def fake(self, *logs: str) -> Api:
        """Returns a sweep of one failed Merge - Auto run for each log, runs 1 and up,
        where job 5 and up failed."""
        n = len(logs)
        routes: dict[str, str | Exception] = {
            **{rf"jobs/{5 + i}/logs$": log for i, log in enumerate(logs)},
            **{rf"runs/{1 + i}/jobs": lines(job(5 + i, self.JOB)) for i in range(n)},
        }
        runs = lines(*map(merge_auto, range(1, n + 1)))
        rest = api([], [], "", **{MERGE_AUTO: runs}).routes
        return Api({**routes, **{k: v for k, v in rest.items() if k not in routes}})

    def line(self, id: int, error: str, *prs: int) -> str:
        """Returns the line of job id, whose runs are of the pull requests prs."""
        runs = ", ".join(f"Merge - Auto #{pr}" for pr in prs)
        count = f"{len(prs)} failure{'' if len(prs) == 1 else 's'}"
        return (
            f"• `{runs} / {self.JOB}`: {count}, "
            f"<{URL}/actions/runs/1/job/{id}|job>. Error: `{error}`"
        )

    def test_should_post_the_job_and_its_first_error(self) -> None:
        _, result = run_sweep(self.fake(fixture("merge_auto")))
        assert slack(result) == f"*CI failures*\n{self.line(5, STACKED, 12541)}"

    def test_should_post_each_error_on_its_own_line(self) -> None:
        _, result = run_sweep(self.fake(fixture("merge_auto"), WORKFLOWS))
        workflows = (
            "The App cannot turn on auto-merge for a pull request that changes a"
            " workflow."
        )
        assert slack(result) == (
            f"*CI failures*\n{self.line(5, STACKED, 12541)}\n"
            f"{self.line(6, workflows, 12542)}"
        )

    def test_should_put_one_error_of_two_runs_on_one_line(self) -> None:
        merge = fixture("merge_auto")
        _, result = run_sweep(self.fake(merge, merge))
        assert slack(result) == f"*CI failures*\n{self.line(5, STACKED, 12541, 12542)}"

    def test_should_name_the_pull_request_of_a_run_with_only_infra_faults(
        self,
    ) -> None:
        _, result = run_sweep(self.fake(fixture("disk_full")))
        assert slack(result) == (
            "*CI failures*\n• `Merge - Auto #12541` has only infrastructure faults"
            f" and got no rerun: {self.JOB}, <{URL}/actions/runs/1|run>"
        )

    def test_should_have_a_run_name_with_the_pull_request_of_the_input(self) -> None:
        text = (ROOT / ".github" / "workflows" / "merge.auto.yaml").read_text()
        workflow = yaml.safe_load(text)
        assert "pr" in workflow[True]["workflow_dispatch"]["inputs"]
        assert workflow["run-name"] == "Merge - Auto #${{ inputs.pr }}"

    def test_should_file_no_issue(self) -> None:
        fake = self.fake(fixture("merge_auto"))
        run_sweep(fake)
        assert fake.posted(r"issues") == []

    def test_should_post_the_same_error_of_another_pull_request(self) -> None:
        merge = fixture("merge_auto")
        _, first = run_sweep(self.fake(merge))
        post = digest(first, URL)
        assert post is not None
        posts = record({}, post.sent, UNTIL)
        _, again = run_sweep(self.fake(merge))
        repeats(again, posts, UNTIL + timedelta(hours=2))
        assert digest(again, URL) is None
        _, other = run_sweep(self.fake(merge))
        for f in other.failures:
            f.run = {**f.run, "display_title": "Merge - Auto #12600"}
        repeats(other, posts, UNTIL + timedelta(hours=2))
        assert slack(other) is not None


class TestDigest:
    def main_api(
        self, jobs: dict[int, list[dict[str, Any]]], log: str, **more: Any
    ) -> Api:
        """Returns a sweep of a push to main, run 1, and a Nightly run, run 3, with
        the failed jobs of each run in jobs."""
        return api(
            [],
            jobs.get(1, []),
            log,
            **{
                r"actions/runs\?event=push": lines(push(1)) if 1 in jobs else "",
                r"workflows/nightly\.yaml/runs\?event=schedule": (
                    lines(nightly(3, name="Nightly")) if 3 in jobs else ""
                ),
                r"runs/3/jobs": lines(*jobs.get(3, [])),
                **more,
            },
        )

    def test_should_put_the_runs_of_one_test_on_one_line(self) -> None:
        name = "Integration / Test (ubuntu) / console-2"
        fake = self.main_api(
            {1: [job(5, name)], 3: [job(6, name)]},
            fixture("integration"),
            **{
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
                r"issues/77/comments$": "{}",
            },
        )
        _, result = run_sweep(fake)
        assert slack(result) == (
            "*CI failures*\n"
            "• `integration task/ni_counter_read_forms`: 2 failures, "
            f"<{URL}/actions/runs/1/job/6|job>. Error: `{LOCATOR}`"
        )

    def test_should_put_each_job_of_one_run_on_its_own_line(self) -> None:
        jobs = [job(5, "Check the TypeScript support window"), job(6, "TS / Test")]
        fake = self.main_api({3: jobs}, SUPPORT_WINDOW)
        fake.routes = {r"jobs/6/logs$": STEP_TIMEOUT, **fake.routes}
        _, result = run_sweep(fake)
        assert slack(result) == (
            "*CI failures*\n"
            "• `Nightly / Check the TypeScript support window`: 1 failure, "
            f"<{URL}/actions/runs/1/job/5|job>. Error: `The check uses TypeScript"
            " 5.8.3: change versions to 5.9.3`\n"
            f"• `Nightly / TS / Test`: 1 failure, <{URL}/actions/runs/1/job/6|job>."
            " Error: `The action 'Test in WebKit' has timed out after 25 minutes.`"
        )

    def test_should_keep_apart_jobs_of_one_name_in_two_workflows(self) -> None:
        name = "Relay the failure"
        fake = self.main_api(
            {1: [job(5, name)], 3: [job(6, name)]}, "main.go:3:1: syntax error"
        )
        _, result = run_sweep(fake)
        assert slack(result) == (
            "*CI failures*\n"
            f"• `Nightly / {name}`: 1 failure, <{URL}/actions/runs/1/job/6|job>\n"
            f"• `CI / {name}`: 1 failure, <{URL}/actions/runs/1/job/5|job>"
        )

    def test_should_put_test_lines_before_job_lines(self) -> None:
        fake = self.main_api(
            {1: [job(5, "Integration / Test (ubuntu) / console-2")], 3: [job(6, "x")]},
            "main.go:3:1: syntax error",
            **{r"^repos/synnaxlabs/synnax/issues$": "77\n"},
        )
        fake.routes = {r"jobs/5/logs$": fixture("integration"), **fake.routes}
        _, result = run_sweep(fake)
        text = slack(result)
        assert text is not None
        assert [line[:12] for line in text.split("\n")[1:]] == [
            "• `integrati",  # cspell:ignore integrati
            "• `Nightly /",
        ]

    def test_should_fold_the_jobs_of_one_run_that_share_an_error(self) -> None:
        jobs = [job(5, "TS / Test"), job(6, "Py / Test")]
        fake = self.main_api({3: jobs}, STEP_TIMEOUT)
        _, result = run_sweep(fake)
        assert slack(result) == (
            "*CI failures*\n"
            f"• `Nightly`: 2 jobs failed: TS / Test, Py / Test, <{URL}/actions/runs/3"
            "|run>. Error: `The action 'Test in WebKit' has timed out after 25"
            " minutes.`"
        )

    def test_should_fold_the_jobs_of_a_run_past_the_line_cap(self) -> None:
        jobs = [job(i, f"Job {i}") for i in range(5, 9)]
        fake = self.main_api({3: jobs}, "")
        logs = {rf"jobs/{i}/logs$": f"##[error]Step {i} broke.\n" for i in range(5, 9)}
        fake.routes = {**logs, **fake.routes}
        _, result = run_sweep(fake)
        assert slack(result) == (
            "*CI failures*\n"
            "• `Nightly`: 4 jobs failed: Job 5, Job 6, Job 7, and 1 more, "
            f"<{URL}/actions/runs/3|run>"
        )

    def test_should_name_the_first_of_many_failed_tests(self) -> None:
        fake = self.main_api({1: [job(5, "TS / Test")]}, fixture("vitest_many"))
        _, result = run_sweep(fake)
        text = slack(result)
        assert text is not None
        assert text.endswith(
            ". Error: `8 tests failed, first client/ts/src/ethercat/master/"
            "where.spec.ts: live list order &gt; should order names by lower case`"
        )

    def test_should_keep_the_inline_code_of_an_error_with_backticks(self) -> None:
        fake = self.main_api({1: [job(5, "lint / Go")]}, "##[error]Run `go vet` now\n")
        _, result = run_sweep(fake)
        text = slack(result)
        assert text is not None
        assert text.endswith(". Error: `Run 'go vet' now`")

    def test_should_cut_a_long_error_to_max_cause(self) -> None:
        error = "x" * (triage_failures.MAX_CAUSE + 40)
        fake = self.main_api({1: [job(5, "lint / Go")]}, f"##[error]{error}\n")
        _, result = run_sweep(fake)
        text = slack(result)
        assert text is not None
        cut = "x" * (triage_failures.MAX_CAUSE - 1) + "…"
        assert text.endswith(f". Error: `{cut}`")

    def test_should_post_a_startup_failure(self) -> None:
        fake = self.main_api({}, "")
        failed = run(
            3,
            name="Nightly",
            event="schedule",
            conclusion="startup_failure",
            head_branch="main",
        )
        fake.routes[r"workflows/nightly\.yaml/runs\?event=schedule"] = lines(failed)
        _, result = run_sweep(fake)
        assert slack(result) == (
            "*CI failures*\n"
            f"• `Nightly`: 1 failure, <{URL}/actions/runs/3|job>. Error: `startup"
            " failure`"
        )

    def test_should_keep_a_test_apart_from_the_jobs_of_its_run(self) -> None:
        jobs = [
            job(5, "Integration / Test (ubuntu) / console-2"),
            job(6, "lint / Go"),
            job(7, "lint / Python"),
        ]
        fake = self.main_api(
            {1: jobs},
            "main.go:3:1: syntax error",
            **{r"^repos/synnaxlabs/synnax/issues$": "77\n"},
        )
        fake.routes = {r"jobs/5/logs$": fixture("integration"), **fake.routes}
        _, result = run_sweep(fake)
        assert slack(result) == (
            "*CI failures*\n"
            "• `integration task/ni_counter_read_forms`: 1 failure, "
            f"<{URL}/actions/runs/1/job/5|job>. Error: `{LOCATOR}`\n"
            f"• `CI / lint / Go`: 1 failure, <{URL}/actions/runs/1/job/6|job>\n"
            f"• `CI / lint / Python`: 1 failure, <{URL}/actions/runs/1/job/7|job>"
        )

    def test_should_not_post_a_merge_group_failure(self) -> None:
        fake = api(
            [run(1), run(3, head_branch="gh-readonly-queue/main/pr-10736-f00")],
            [job(5, "Integration / Test (ubuntu) / console-2")],
            fixture("integration"),
            **{
                r"runs/3/jobs": lines(
                    job(6, "Integration / Test (ubuntu) / console-2")
                ),
                r"pulls/1073[56]$": "abc\n",
                r"ci\.yaml/runs\?head_sha=abc": "\n",
                r"^repos/synnaxlabs/synnax/issues$": "77\n",
                r"issues/77/comments$": "{}",
            },
        )
        _, result = run_sweep(fake)
        assert [f.issue for f in result.failures] == [77, 77]
        assert len(fake.posted(r"issues$")) == 1
        assert digest(result, URL) is None


class TestSlack:
    KEY = "integration task/ni_counter_read_forms"

    def known(self, failures: int, after: bool = False, main: bool = False) -> Api:
        """Returns a sweep of one failure of a test whose open issue recorded failures
        in the last day: in the hours before the window, or after its start when the
        last sweep wrote them. The failure is in a merge group, or in a push to main
        when main is True."""
        opened = SINCE - timedelta(days=3)
        issue = {
            "number": 12,
            "body": f"<!-- flake-key: {self.KEY} -->\n"
            "`gh-readonly-queue/main/pr-10600-a`",
            "created_at": opened.isoformat(),
        }
        step = timedelta(minutes=1) if after else -timedelta(hours=1)
        comments = [
            comment(
                f"Failed again. [job]({URL}/actions/runs/9/job/{i})", SINCE + step * i
            )
            for i in range(1, failures + 1)
        ]
        return api(
            [] if main else [run()],
            [job(5, "Integration / Test (ubuntu) / console-2")],
            fixture("integration"),
            **{
                r"actions/runs\?event=push": lines(push()) if main else "",
                r"issues\?labels=flake": lines(issue),
                r"pulls/10735$": "abc\n",
                r"ci\.yaml/runs\?head_sha=abc": "\n",
                r"issues/12/comments\?": lines(
                    *comments, comment("Failed again. old", opened)
                ),
                r"issues/12/comments$": "{}",
            },
        )

    @pytest.mark.parametrize("main", [False, True])
    def test_should_not_post_a_known_flake_below_the_rate(self, main: bool) -> None:
        fake = self.known(RATE - 2, main=main)
        _, result = run_sweep(fake)
        assert [(f.category, f.alert) for f in result.failures] == [("known", False)]
        assert len(fake.posted(r"issues/12/comments$")) == 1
        assert digest(result, URL) is None

    def test_should_post_a_known_flake_that_reaches_the_rate(self) -> None:
        _, result = run_sweep(self.known(RATE - 1))
        assert slack(result) == (
            "*CI failures*\n"
            f"• `{self.KEY}`: {RATE} failures in 24 hours, "
            f"<{URL}/actions/runs/1/job/5|job>. Error: `{LOCATOR}`"
        )

    def test_should_count_the_failures_the_last_sweep_wrote(self) -> None:
        _, result = run_sweep(self.known(RATE - 1, after=True))
        assert [f.alert for f in result.failures] == [True]

    def test_should_not_post_again_an_issue_the_last_sweep_filed(self) -> None:
        issue = {
            "number": 12,
            "body": f"<!-- flake-key: {self.KEY} -->\n"
            f"[job]({URL}/actions/runs/9/job/1)",
            "created_at": (SINCE + timedelta(minutes=2)).isoformat(),
        }
        fake = self.known(0)
        fake.routes[r"issues\?labels=flake"] = lines(issue)
        _, result = run_sweep(fake)
        assert [(f.category, f.alert) for f in result.failures] == [("known", False)]
        assert digest(result, URL) is None

    def test_should_post_the_rate_only_once(self) -> None:
        _, result = run_sweep(self.known(RATE))
        assert digest(result, URL) is None

    def queue_break(self, *heads: str) -> Api:
        """Returns a sweep where a job with no single failed test failed in the merge
        groups of heads."""
        runs = [run(i, head_branch=h) for i, h in enumerate(heads, 1)]
        name = "Integration / build / Build (ubuntu-build-bot)"
        return api(
            runs,
            [job(5, name)],
            "main.go:3:1: syntax error",
            **{
                r"runs/\d+/jobs": lines(job(5, name)),
                r"pulls/\d+$": "abc\n",
                r"ci\.yaml/runs\?head_sha=abc": "\n",
            },
        )

    def test_should_not_post_a_queue_break_of_one_pull_request(self) -> None:
        _, result = run_sweep(self.queue_break(QUEUE, QUEUE))
        assert [f.category for f in result.failures] == ["new", "new"]
        assert digest(result, URL) is None

    def test_should_not_post_a_queue_break_across_pull_requests(self) -> None:
        other = "gh-readonly-queue/main/pr-10736-f00"
        _, result = run_sweep(self.queue_break(QUEUE, other))
        assert [f.category for f in result.failures] == ["new", "new"]
        assert digest(result, URL) is None

    @pytest.mark.parametrize("main", [True, False])
    def test_should_post_a_failure_that_a_failed_sweep_filed_only_on_main(
        self, main: bool
    ) -> None:
        issue = {
            "number": 12,
            "body": f"<!-- flake-key: {self.KEY} -->\n"
            f"[job]({URL}/actions/runs/1/job/5)",
            "created_at": (SINCE + timedelta(minutes=5)).isoformat(),
        }
        fake = self.known(0, main=main)
        fake.routes[r"issues\?labels=flake"] = lines(issue)
        _, result = run_sweep(fake)
        assert [(f.seen, f.alert) for f in result.failures] == [(True, main)]
        assert fake.posted("issues") == []
        assert (digest(result, URL) is not None) == main

    def test_should_post_a_flake_list_test_with_no_issue_or_fix(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        fake = api(
            [],
            [job(5, "driver / Test")],
            BAZEL,
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly),
                r"^repos/synnaxlabs/synnax/issues$": "78\n",
            },
        )
        _, result = run_sweep(fake)
        text = slack(result)
        assert text is not None
        assert text.split("\n")[1:] == [
            f"• `{result.failures[0].what()}`: 1 failure, "
            f"<{URL}/actions/runs/1/job/5|job>"
        ]

    def test_should_not_post_a_flake_list_test_with_an_open_fix(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        fake = api(
            [],
            [job(5, "driver / Test")],
            BAZEL,
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly),
                r"^search/issues": lines({"number": 8964, "title": "Fix device_test"}),
                r"^repos/synnaxlabs/synnax/issues$": "78\n",
            },
        )
        _, result = run_sweep(fake)
        assert result.failures[0].fix == 8964
        assert digest(result, URL) is None

    def test_should_link_the_open_fix_of_a_posted_flake(self) -> None:
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        fake = api(
            [],
            [job(5, "driver / Test")],
            BAZEL,
            **{
                r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly),
                r"^repos/synnaxlabs/synnax/issues$": "78\n",
            },
        )
        _, result = run_sweep(fake)
        result.failures[0].fix = 8964
        text = slack(result)
        assert text is not None
        assert text.split("\n")[1].endswith(
            f"<{URL}/actions/runs/1/job/5|job>, fix open in <{URL}/pull/8964|#8964>"
        )


class TestRepeats:
    BUILD = "Integration / build (windows)"
    LINT = "lint / Go"

    def result(self, *names: str) -> Result:
        """Returns a sweep where the Nightly jobs of names failed with no test."""
        nightly = run(event="schedule", conclusion="failure", head_branch="main")
        jobs = [job(i, n) for i, n in enumerate(names, 5)]
        fake = api(
            [],
            jobs,
            "main.go:3:1: syntax error",
            **{r"workflows/nightly\.yaml/runs\?event=schedule": lines(nightly)},
        )
        return run_sweep(fake)[1]

    def post(self, name: str, at: datetime, n: int = 1) -> dict[str, dict[str, Any]]:
        group = f"no test failed: CI: {name}"
        key = hashlib.sha256(group.encode()).hexdigest()[:16]
        return {key: {"at": at.isoformat(), "n": n}}

    def test_should_not_post_a_digest_of_only_repeats(self) -> None:
        result = self.result(self.BUILD)
        repeats(result, self.post(self.BUILD, UNTIL - timedelta(hours=2), 11), UNTIL)
        assert digest(result, URL) is None

    def apart(self) -> Result:
        """Returns a sweep where BUILD and LINT failed with no test in two runs."""
        build, lint = self.result(self.BUILD), self.result(self.LINT)
        for f in lint.failures:
            f.run = {**f.run, "id": 2}
            f.job = {**f.job, "html_url": f"{URL}/actions/runs/2/job/6"}
        return Result(failures=build.failures + lint.failures)

    def test_should_not_post_a_repeat(self) -> None:
        result = self.result(self.BUILD, self.LINT)
        repeats(result, self.post(self.BUILD, UNTIL - timedelta(hours=2), 11), UNTIL)
        assert slack(result) == (
            "*CI failures*\n"
            f"• `CI / {self.LINT}`: 1 failure, <{URL}/actions/runs/1/job/6|job>"
        )

    def test_should_keep_each_job_line(self) -> None:
        post = digest(self.result(self.BUILD, self.LINT), URL)
        assert post is not None
        assert post.text.endswith(f"<{URL}/actions/runs/1/job/6|job>")
        both = {**self.post(self.BUILD, UNTIL), **self.post(self.LINT, UNTIL)}
        assert post.sent == {k: v["n"] for k, v in both.items()}

    def notice(self, path: Path) -> dict[str, dict[str, Any]]:
        text = path.read_text()
        prefix = "::notice title=Posted failures::"
        assert text.startswith(prefix)
        posts: dict[str, dict[str, Any]] = json.loads(text[len(prefix) :])
        return posts

    def test_should_post_a_failure_as_new_again_after_a_day(
        self, tmp_path: Path
    ) -> None:
        result = self.result(self.BUILD)
        old = self.post(self.BUILD, UNTIL - timedelta(hours=25), 11)
        report(tmp_path, result, old, UNTIL, URL)
        text = json.loads((tmp_path / "slack.json").read_text())["text"]
        assert f"• `CI / {self.BUILD}`: 1 failure, " in text
        assert self.notice(tmp_path / "posts.sent.txt") == self.post(self.BUILD, UNTIL)
        assert not (tmp_path / "posts.txt").exists()

    def test_should_not_keep_a_new_failure_when_the_post_fails(
        self, tmp_path: Path
    ) -> None:
        result = self.result(self.BUILD, self.LINT)
        at = UNTIL - timedelta(hours=2)
        report(tmp_path, result, self.post(self.BUILD, at, 11), UNTIL, URL)
        repeat = self.post(self.BUILD, at, 12)
        assert self.notice(tmp_path / "posts.txt") == repeat
        sent = self.notice(tmp_path / "posts.sent.txt")
        assert sent == {**repeat, **self.post(self.LINT, UNTIL)}

    def test_should_write_no_notice_when_nothing_was_posted(
        self, tmp_path: Path
    ) -> None:
        report(tmp_path, Result(), {}, UNTIL, URL)
        assert not (tmp_path / "posts.txt").exists()
        assert not (tmp_path / "posts.sent.txt").exists()
        assert not (tmp_path / "slack.json").exists()
        assert (tmp_path / "summary.md").read_text() == "No failed jobs.\n"

    def test_should_not_keep_a_failure_that_a_long_digest_cut(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        result = self.apart()
        header = "*CI failures*\n"
        first = f"• `CI / {self.BUILD}`: 1 failure, <{URL}/actions/runs/1/job/5|job>"
        monkeypatch.setattr(triage_failures, "MAX_SLACK", len(header + first))
        post = digest(result, URL)
        assert post is not None
        assert post.text == f"{header}{first}\n… more in the run summary."
        assert post.sent == {k: v["n"] for k, v in self.post(self.BUILD, UNTIL).items()}

    def test_should_keep_every_failure_a_sweep_posted_over_the_cap(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(triage_failures, "MAX_POSTED", 2)
        older = {
            **self.post(self.BUILD, UNTIL - timedelta(hours=3)),
            **self.post(self.LINT, UNTIL - timedelta(hours=2)),
        }
        kept = record(older, {"a": 1}, UNTIL)
        assert kept == {
            **self.post(self.LINT, UNTIL - timedelta(hours=2)),
            "a": {"at": UNTIL.isoformat(), "n": 1},
        }
        kept = record(older, {"a": 1, "b": 2, "c": 3}, UNTIL)
        assert sorted(kept) == ["a", "b", "c"]

    def test_should_read_no_posts_before_the_first_sweep(self) -> None:
        fake = Api({r"report\.ci-failures\.yaml/runs\?status": ""})
        assert posted(fake, REPO) == {}

    def test_should_keep_the_first_post_and_add_the_failures(self) -> None:
        result = self.result(self.BUILD)
        at = UNTIL - timedelta(hours=2)
        kept = repeats(result, self.post(self.BUILD, at, 11), UNTIL)
        assert kept == self.post(self.BUILD, at, 12)

    def test_should_drop_a_post_older_than_a_day(self) -> None:
        old = self.post(self.BUILD, UNTIL - timedelta(hours=25))
        assert repeats(Result(), old, UNTIL) == {}

    def test_should_keep_no_failure_that_was_not_posted(self) -> None:
        result = self.result(self.BUILD)
        for f in result.failures:
            f.alert = False
        assert repeats(result, {}, UNTIL) == {}

    def test_should_read_the_posts_the_last_sweep_kept(self) -> None:
        kept = self.post(self.BUILD, UNTIL)
        fake = Api(
            {
                r"report\.ci-failures\.yaml/runs\?status": "40\n",
                r"runs/40/jobs": "7\n",
                r"check-runs/7/annotations": json.dumps(kept) + "\n",
            }
        )
        assert posted(fake, REPO) == kept


class TestStuckNightly:
    """A scheduled Nightly that only infra faults stopped."""

    HEADER = "*CI failures*\n"

    def fake(self, failed: dict[str, Any], jobs: int = 1, newest: int = 1) -> Api:
        """Returns a sweep of the run failed, where jobs jobs filled the disk."""
        source = {
            "schedule": r"workflows/nightly\.yaml/runs\?event=schedule",
            "workflow_dispatch": DISPATCHED,
        }.get(failed["event"], r"actions/runs\?event=push")
        return api(
            [],
            [job(i, f"core / Test {i}") for i in range(1, jobs + 1)],
            fixture("disk_full"),
            **{
                source: lines(failed),
                r"actions/runs/1$": lines(failed),
                r"workflows/7/runs\?branch=main": f"{newest}\n",
            },
        )

    def test_should_not_post_while_the_rerun_can_fix_it(self) -> None:
        _, result = run_sweep(self.fake(nightly(name="Nightly")))
        assert result.reruns == {1: "rerun"}
        assert slack(result) is None

    def test_should_post_one_line_after_the_rerun(self) -> None:
        fake = self.fake(nightly(name="Nightly", run_attempt=2), jobs=5)
        _, result = run_sweep(fake)
        assert fake.posted("rerun") == []
        assert slack(result) == (
            f"{self.HEADER}• `Nightly` still has only infrastructure faults after its "
            "rerun: core / Test 1, core / Test 2, core / Test 3, and 2 more, "
            f"<{URL}/actions/runs/1|run>"
        )

    @pytest.mark.parametrize(
        "failed",
        [nightly(name="Nightly"), dispatched()],
        ids=["scheduled", "dispatched"],
    )
    def test_should_post_a_nightly_that_cannot_rerun(
        self, failed: dict[str, Any]
    ) -> None:
        _, result = run_sweep(self.fake(failed, newest=99))
        assert slack(result) == (
            f"{self.HEADER}• `Nightly` has only infrastructure faults and got no rerun:"
            f" core / Test 1, <{URL}/actions/runs/1|run>"
        )

    @pytest.mark.parametrize("tries", range(MAX_TRIES))
    def test_should_post_a_refused_rerun_only_on_the_last_try(self, tries: int) -> None:
        fake = self.fake(nightly(name="Nightly"))
        fake.routes = {**fake.routes, r"rerun-failed-jobs$": MISSING}
        sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=False)
        result = sweep(sweeper, SINCE, UNTIL, {1: tries})
        last = tries == MAX_TRIES - 1
        assert (slack(result) is not None) == last
        assert result.unread == ({} if last else {1: tries + 1})

    def test_should_post_one_time(self, tmp_path: Path) -> None:
        fake = self.fake(nightly(name="Nightly", run_attempt=2), jobs=2)
        report(tmp_path, run_sweep(fake)[1], {}, UNTIL, URL)
        notice = (tmp_path / "posts.sent.txt").read_text()
        posts = json.loads(notice.split("::", 2)[2])
        # The latest sweep that can read the run again.
        later = UNTIL + NIGHTLY_CREATED + MAX_WINDOW - timedelta(minutes=1)
        result = run_sweep(fake)[1]
        repeats(result, posts, later)
        assert digest(result, URL) is None

    @pytest.mark.parametrize(
        "fields",
        [
            pytest.param({"conclusion": "cancelled"}, id="cancelled"),
            pytest.param({"status": "in_progress", "conclusion": None}, id="running"),
        ],
    )
    @pytest.mark.parametrize("tries", [{}, {1: 1}], ids=["window", "unread"])
    def test_should_not_post_a_run_that_did_not_fail(
        self, fields: dict[str, Any], tries: dict[int, int]
    ) -> None:
        fake = self.fake({**nightly(run_attempt=2), **fields})
        sweeper = Sweep(api=fake, write=fake, repo=REPO, flakes=FLAKES, dry_run=False)
        assert slack(sweep(sweeper, SINCE, UNTIL, tries)) is None

    def test_should_not_post_a_push_to_main(self) -> None:
        _, result = run_sweep(self.fake(push(run_attempt=2)))
        assert [f.category for f in result.failures] == ["infra"]
        assert slack(result) is None

    def test_should_look_further_back_only_for_the_nightly(self) -> None:
        fake = api([], [], "")
        run_sweep(fake)
        created = {
            source: next(c[0] for c in fake.calls if source in c[0]).split(">=")[1]
            for source in (
                "event=merge_group",
                "event=schedule",
                "event=workflow_dispatch",
                "event=push",
            )
        }
        assert created == {
            "event=merge_group": "2026-12-09T09:00:00Z&per_page=100",
            "event=schedule": "2026-12-07T15:00:00Z&per_page=100",
            "event=workflow_dispatch": "2026-12-07T15:00:00Z&per_page=100",
            "event=push": "2026-12-09T09:00:00Z&per_page=100",
        }


class TestTimeLimit:
    """A Nightly or Test - HITL run that ended cancelled."""

    LIMIT = "The job has exceeded the maximum execution time of 45m0s"
    BY_PERSON = "The run was canceled by @someone.\nThe operation was canceled."
    NAME = "CI / Python client / Test (macos-26-intel, Python 3.15t)"

    def fake(
        self, ended: dict[str, Any], annotations: dict[int, str | Exception]
    ) -> Api:
        """Returns a sweep of the run ended, which a job time limit or a person
        cancelled. Job 5 passed its tests until then, job 6 was cancelled, job 7 got no
        runner, and job 8 is the gate."""
        source = {
            "Test - HITL": HITL,
            "Nightly": r"workflows/nightly\.yaml/runs\?event=schedule",
        }[ended["name"]]
        ended = {**ended, "conclusion": "cancelled"}
        jobs = [
            job(5, self.NAME, "cancelled"),
            job(6, "core / Test", "cancelled"),
            job(7, "Notify", "cancelled", runner=0),
            job(8, "CI / OK"),
        ]
        notes = {rf"check-runs/{i}/annotations": n for i, n in annotations.items()}
        # A pattern matches in order, so the ones of a job come before the one of all.
        routes = {
            **notes,
            **api(
                [],
                jobs,
                "##[error]The operation was canceled.\n",
                **{
                    source: lines(ended),
                    r"actions/runs/1$": lines(ended),
                    r"workflows/7/runs\?branch=main": "1\n",
                },
            ).routes,
        }
        return Api(routes)

    def test_should_rerun_a_nightly_that_a_time_limit_ended(self) -> None:
        fake = self.fake(nightly(name="Nightly"), {5: self.LIMIT})
        _, result = run_sweep(fake)
        assert [(f.job["id"], f.category) for f in result.failures] == [(5, "infra")]
        assert result.reruns == {1: "rerun"}
        assert len(fake.posted(r"runs/1/rerun-failed-jobs$")) == 1
        assert slack(result) is None

    def test_should_post_one_line_when_the_rerun_times_out(self) -> None:
        fake = self.fake(
            nightly(name="Nightly", run_attempt=2), {5: self.LIMIT, 6: self.LIMIT}
        )
        _, result = run_sweep(fake)
        assert fake.posted("rerun") == []
        assert slack(result) == (
            "*CI failures*\n• `Nightly` still has only infrastructure faults after its"
            f" rerun: {self.NAME}, core / Test, <{URL}/actions/runs/1|run>"
        )

    def test_should_post_one_line_for_hitl(self) -> None:
        fake = self.fake(hitl(), {5: self.LIMIT})
        _, result = run_sweep(fake)
        assert fake.posted("rerun") == []
        assert slack(result) == (
            "*CI failures*\n• `Test - HITL` has only infrastructure faults and got no"
            f" rerun: {self.NAME}, <{URL}/actions/runs/1|run>"
        )

    @pytest.mark.parametrize("attempt", [1, 2])
    @pytest.mark.parametrize(
        "ended", [nightly(name="Nightly"), hitl()], ids=["nightly", "hitl"]
    )
    @pytest.mark.parametrize(
        "annotations",
        [
            pytest.param({5: BY_PERSON, 6: BY_PERSON}, id="person"),
            pytest.param({5: LIMIT, 6: BY_PERSON}, id="person-after-a-time-limit"),
            pytest.param({5: LIMIT, 7: BY_PERSON}, id="person-while-a-job-waits"),
            pytest.param({}, id="no-annotation"),
        ],
    )
    def test_should_stay_silent_when_no_time_limit_ended_the_run(
        self, annotations: dict[int, str], ended: dict[str, Any], attempt: int
    ) -> None:
        fake = self.fake({**ended, "run_attempt": attempt}, {**annotations})
        _, result = run_sweep(fake)
        assert result.failures == []
        assert fake.posted("") == []
        assert slack(result) is None

    def test_should_read_a_waiting_job_only_after_a_time_limit(self) -> None:
        fake = self.fake(nightly(name="Nightly"), {5: self.BY_PERSON})
        run_sweep(fake)
        assert not any("check-runs/7/" in c[0] for c in fake.calls)

    @pytest.mark.parametrize(
        "annotations",
        [
            pytest.param({5: MISSING}, id="running-job"),
            pytest.param({5: LIMIT, 7: MISSING}, id="waiting-job"),
        ],
    )
    def test_should_read_the_run_again_when_the_annotations_fail(
        self, annotations: dict[int, str | Exception]
    ) -> None:
        _, result = run_sweep(self.fake(nightly(name="Nightly"), annotations))
        assert result.failures == []
        assert result.unread == {1: 1}


class TestFixPr:
    def test_should_not_match_a_longer_name(self) -> None:
        fake = api(
            [],
            [],
            "",
            **{
                r"^search/issues": lines({"number": 1, "title": "Fix stream_read_test"})
            },
        )
        sweeper, _ = run_sweep(fake)
        test = FailedTest(file="core/read_test.go", name="x")
        assert sweeper.fix_pr(test) is None

    def test_should_not_match_a_generic_name(self) -> None:
        fake = api(
            [],
            [],
            "",
            **{r"^search/issues": lines({"number": 1, "title": "Fix flaky index"})},
        )
        sweeper, _ = run_sweep(fake)
        assert sweeper.fix_pr(FailedTest(file="src/index.spec.ts", name="x")) is None


class TestSummary:
    def test_should_say_when_nothing_failed(self) -> None:
        assert summary(Result()) == "No failed jobs.\n"
