#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path
from typing import Any

import pytest
import yaml
from scripts_common import FakeGH, stub_env

SCRIPT = Path(__file__).resolve().parents[1] / "shepherd_work.sh"
WORKFLOWS = Path(__file__).resolve().parents[2] / "workflows"


FINDINGS = "<!-- sedosaur_outside_diff -->\n\n- **Bug** `a.go:1`\n"
COMMITTED = "2026-01-01T12:00:00Z"


def review_lines(*ids: int) -> list[str]:
    return [f"review {i} {COMMITTED} u{i}" for i in ids]


QUEUE_BRANCH = "gh-readonly-queue/main/pr-7-base"
URL = "https://github.com/synnaxlabs/synnax/security/code-scanning/"
STREAM_ERROR = "stream error: stream ID 1; CANCEL; received from peer"


def gate_alert(number: int) -> dict[str, object]:
    """Returns an alert open on the ref it was listed for."""
    rule = {"id": "go/incorrect-integer-conversion", "severity": "warning"}
    location = {"path": "pkg/parse.go", "start_line": 10}
    instance = {
        "state": "open",
        "commit_sha": "merge",
        "category": "/language:go",
        "location": location,
    }
    return {
        "number": number,
        "state": "open",
        "html_url": f"{URL}{number}",
        "rule": {**rule, "security_severity_level": "high"},
        "most_recent_instance": instance,
    }


class Harness:
    """A fake gh serving one pull request, its CI runs, alerts, threads, queue
    removals, and comments."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = stub_env(
            self.gh.bin_dir,
            GITHUB_REPOSITORY="synnaxlabs/synnax",
            SHEPHERD_RETRY_SECONDS="0",
            GH_API_RETRY_DELAY="0",
        )
        self.permission("write")
        self.thread_count = 0
        self.review_count = 0
        self.queue_events: list[dict[str, Any]] = []
        self.pull()
        self.ok()
        self.reruns()
        self.runs()
        self.gate("success")
        self.group_gate("success")
        self.group_gate("success", sha="old")
        self.codeql(check="success")
        self.graphql()
        self.comments()

    def permission(self, permission: str) -> None:
        """Serves the permission of the person who left the threads and reviews."""
        self.gh.serve(
            "api */collaborators/someone/permission", {"permission": permission}
        )

    def pull(self, state: str = "clean") -> None:
        self.gh.serve(
            "api */pulls/7",
            {
                "head": {"sha": "head"},
                "base": {"ref": "main"},
                "mergeable_state": state,
            },
        )

    def reruns(self, *runs: tuple[int, str]) -> None:
        """Serves the Agent - Rerun runs, each for a CI run with a status. Call it
        before runs, whose pattern also matches."""
        workflow = yaml.safe_load((WORKFLOWS / "agent.rerun.yaml").read_text())
        title = workflow["run-name"].replace("${{ inputs.pr }}", "7")
        served = [
            {"display_title": title.replace("${{ inputs.run }}", str(i)), "status": s}
            for i, s in runs
        ]
        self.gh.serve("api */agent.rerun.yaml/runs*", {"workflow_runs": served})

    def runs(
        self,
        *conclusions: str | None,
        groups: tuple[str, ...] = (),
        status: str = "completed",
        shas: tuple[str, ...] = (),
    ) -> None:
        """Serves the CI and CodeQL runs on the head, then the merge group runs."""
        runs = [
            {
                "id": i + 1,
                "run_attempt": 2,
                "conclusion": c,
                "status": status,
                "head_branch": "branch",
            }
            for i, c in enumerate(conclusions)
        ]
        runs += [
            {
                "id": 9 + i,
                "conclusion": c,
                "head_branch": QUEUE_BRANCH,
                "head_sha": shas[i] if shas else "group",
            }
            for i, c in enumerate(groups)
        ]
        self.gh.serve("api */actions/*", {"workflow_runs": runs})

    def codeql(
        self,
        *lines: int,
        severity: str = "error",
        security: str | None = "high",
        check: str = "failure",
    ) -> None:
        """Serves the CodeQL check on the head and the open alerts on the merge ref."""
        self.gh.serve("api */commits/*", {"check_runs": [{"conclusion": check}]})
        rule = {"id": "go/x", "severity": severity, "security_severity_level": security}
        alerts = [
            {
                "rule": rule,
                "most_recent_instance": {
                    "location": {"path": "a.go", "start_line": line},
                    "message": {"text": "Bad\n  cast."},
                },
            }
            for line in lines
        ]
        self.gh.serve("api */code-scanning/*", alerts)

    def gate(
        self, conclusion: str, pull: tuple[int, ...] = (), main: tuple[int, ...] = ()
    ) -> None:
        """Serves the CodeQL gate check on the head, and the CodeQL alerts open on the
        merge ref and on main that the gate compares. It must be served before the
        CodeQL check, whose patterns also match."""
        run = {"conclusion": conclusion}
        self.gh.serve("api *check_name=CodeQL%20gate", {"check_runs": [run]})
        self.gh.serve("api */code-scanning/analyses*", [{"commit_sha": "merge"}])
        parents = {"parents": [{"sha": "base"}, {"sha": "head"}]}
        self.gh.serve("api */git/commits/merge", parents)
        for ref, numbers in (("refs/pull/7/merge", pull), ("refs/heads/main", main)):
            alerts = [gate_alert(n) for n in numbers]
            self.gh.serve(f"api *ref={ref}*tool_name=CodeQL*", [alerts])

    def group_gate(self, state: str, sha: str = "group") -> None:
        """Serves the Review gate status of a merge group commit. It must be served
        before the CodeQL check, whose pattern also matches."""
        status = {"context": "Review gate", "state": state}
        self.gh.serve(f"api */commits/{sha}/status", {"statuses": [status]})

    def ok(self, conclusion: str | None = None) -> None:
        jobs = [{"name": "OK", "conclusion": conclusion}]
        self.gh.serve("api */jobs*", {"jobs": jobs})

    def threads(self, count: int) -> None:
        self.thread_count = count
        self.graphql()

    def removed(
        self, at: str, reason: str = "failed_checks", actor: str = "Bot"
    ) -> None:
        self.queue_events = [
            {"createdAt": at, "reason": reason, "actor": {"__typename": actor}}
        ]
        self.graphql()

    def enqueued(self) -> None:
        """An added event, which the query selects no fields of."""
        self.queue_events = [{}]
        self.graphql()

    def graphql(self) -> None:
        last = {"author": {"login": "someone", "__typename": "User"}}
        node = {"id": "t", "isResolved": False, "comments": {"nodes": [last]}}
        pull = {
            "author": {"login": "agent"},
            "reviewThreads": {"nodes": [node] * self.thread_count},
            "reviews": {
                "nodes": [
                    {
                        "databaseId": i + 1,
                        "state": "COMMENTED",
                        "body": "A bug.",
                        "url": f"u{i + 1}",
                        "submittedAt": COMMITTED,
                        "author": {"login": "someone", "__typename": "User"},
                    }
                    for i in range(self.review_count)
                ]
            },
            "commits": {"nodes": [{"commit": {"committedDate": COMMITTED}}]},
            "timelineItems": {"nodes": self.queue_events},
        }
        self.gh.serve("api graphql", {"data": {"repository": {"pullRequest": pull}}})

    def reviews(self, count: int = 0) -> None:
        self.review_count = count
        self.graphql()

    def comments(self, outside: bool = False) -> None:
        user = {"login": "sedosaur[bot]", "type": "Bot"}
        at = "2026-01-01T00:00:00Z"
        found = [{"user": user, "body": FINDINGS, "created_at": at, "updated_at": at}]
        self.gh.serve("api */comments*", found if outside else [])

    def run(self) -> list[str]:
        result = subprocess.run(
            [str(SCRIPT), "7"], env=self.env, capture_output=True, text=True, check=True
        )
        return result.stdout.splitlines()


@pytest.fixture
def gh(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestShepherdWork:
    """Lists the work a pull request needs before it is done."""

    def test_should_print_nothing_for_a_done_pull_request(self, gh: Harness) -> None:
        gh.runs("success")
        assert gh.run() == []

    @pytest.mark.parametrize(
        "pattern",
        ["api */pulls/7", "api */actions/*", "api graphql", "api */comments*"],
    )
    def test_should_retry_a_reset_stream(self, gh: Harness, pattern: str) -> None:
        gh.pull(state="dirty")
        gh.gh.fail(pattern, STREAM_ERROR)
        assert gh.run() == ["conflict"]

    def test_should_report_no_review_work_of_a_reader(self, gh: Harness) -> None:
        gh.permission("read")
        gh.runs("success")
        gh.threads(2)
        gh.reviews(1)
        assert gh.run() == []

    def test_should_report_a_conflict(self, gh: Harness) -> None:
        gh.pull(state="dirty")
        assert gh.run() == ["conflict"]

    def test_should_report_no_conflict_while_github_computes_it(
        self, gh: Harness
    ) -> None:
        gh.pull(state="unknown")
        assert gh.run() == []

    def test_should_report_a_failed_ci_run_on_the_head(self, gh: Harness) -> None:
        gh.runs("failure")
        assert gh.run() == ["ci 1 2"]

    def test_should_ignore_a_ci_run_still_in_progress(self, gh: Harness) -> None:
        gh.runs("")
        assert gh.run() == []

    def test_should_report_a_failed_ok_job_in_a_run_in_progress(
        self, gh: Harness
    ) -> None:
        gh.runs(None)
        gh.ok("failure")
        assert gh.run() == ["ci 1 2"]

    @pytest.mark.parametrize(
        "status", ["queued", "in_progress", "waiting", "pending", "requested"]
    )
    def test_should_leave_a_failed_ci_run_to_its_unfinished_rerun(
        self, gh: Harness, status: str
    ) -> None:
        gh.runs(None)
        gh.ok("failure")
        gh.reruns((1, status))
        assert gh.run() == []

    def test_should_report_the_other_work_during_a_rerun(self, gh: Harness) -> None:
        gh.pull(state="dirty")
        gh.runs("failure")
        gh.reruns((1, "in_progress"))
        gh.threads(count=1)
        gh.reviews(count=1)
        assert gh.run() == ["conflict", "threads 1", f"review 1 {COMMITTED} u1"]

    def test_should_report_a_ci_run_that_failed_after_its_rerun(
        self, gh: Harness
    ) -> None:
        gh.runs("failure")
        gh.reruns((1, "completed"))
        assert gh.run() == ["ci 1 2"]

    def test_should_report_a_ci_run_during_the_rerun_of_another(
        self, gh: Harness
    ) -> None:
        """Should match the whole id, since 1 starts 12 and ends 21."""
        gh.runs("failure")
        gh.reruns((12, "queued"), (21, "queued"))
        assert gh.run() == ["ci 1 2"]

    def test_should_fail_when_the_reruns_cannot_be_read(self, gh: Harness) -> None:
        gh.runs("failure")
        gh.gh.fail("api */agent.rerun.yaml/runs*", "gh: Not Found (HTTP 404)")
        with pytest.raises(subprocess.CalledProcessError):
            gh.run()

    def test_should_skip_the_ok_job_without_a_ci_run(self, gh: Harness) -> None:
        gh.pull(state="dirty")
        gh.runs()
        gh.ok("failure")
        assert gh.run() == ["conflict"]

    def test_should_report_each_open_codeql_alert(self, gh: Harness) -> None:
        gh.runs("success")
        gh.codeql(3, 9)
        assert gh.run() == [
            "codeql a.go:3 go/x Bad cast.",
            "codeql a.go:9 go/x Bad cast.",
        ]

    def test_should_report_each_new_alert_of_a_failed_gate(self, gh: Harness) -> None:
        gh.runs("success")
        gh.gate("failure", pull=(1, 5), main=(1,))
        assert gh.run() == [
            "codeql pkg/parse.go:10 go/incorrect-integer-conversion new alert "
            f"#5 {URL}5"
        ]

    def test_should_ignore_the_alerts_of_a_passed_gate(self, gh: Harness) -> None:
        gh.runs("success")
        gh.gate("success", pull=(5,))
        assert gh.run() == []

    def test_should_report_a_queue_removal_after_the_head_commit(
        self, gh: Harness
    ) -> None:
        gh.runs("success", groups=("cancelled",))
        gh.removed(at="2026-01-01T13:00:00Z")
        assert gh.run() == ["queue 9"]
        span = "created=2026-01-01T12:00:00Z..2026-01-01T13:00:00Z"
        assert any(span in call[1] for call in gh.gh.calls())

    @pytest.mark.parametrize(
        ("severity", "security", "blocks"),
        [
            ("warning", "medium", True),
            ("warning", "critical", True),
            ("error", "low", False),
            ("error", None, True),
            ("warning", None, False),
        ],
    )
    def test_should_report_only_alerts_the_ruleset_blocks(
        self, gh: Harness, severity: str, security: str | None, blocks: bool
    ) -> None:
        gh.runs("success")
        gh.codeql(3, severity=severity, security=security)
        assert gh.run() == (["codeql a.go:3 go/x Bad cast."] if blocks else [])

    def test_should_ignore_alerts_while_the_codeql_check_passes(
        self, gh: Harness
    ) -> None:
        gh.runs("success")
        gh.codeql(3, check="success")
        assert gh.run() == []

    def test_should_wait_for_the_codeql_scan_of_the_head(self, gh: Harness) -> None:
        gh.runs(None, status="in_progress")
        gh.codeql(3)
        assert gh.run() == []

    def test_should_prefer_a_failed_merge_group_run(self, gh: Harness) -> None:
        gh.runs("success", groups=("cancelled", "failure"))
        gh.removed(at="2026-01-01T13:00:00Z")
        assert gh.run() == ["queue 10"]

    def test_should_report_a_removal_by_the_review_gate_alone(
        self, gh: Harness
    ) -> None:
        gh.runs("success", groups=("cancelled",))
        gh.group_gate("failure")
        gh.removed(at="2026-01-01T13:00:00Z")
        assert gh.run() == ["queue-gate"]

    def test_should_report_a_failed_run_over_a_failed_review_gate(
        self, gh: Harness
    ) -> None:
        gh.runs("success", groups=("cancelled", "failure"))
        gh.group_gate("failure")
        gh.removed(at="2026-01-01T13:00:00Z")
        assert gh.run() == ["queue 10"]

    def test_should_judge_only_the_newest_group(self, gh: Harness) -> None:
        """Should report a CI break of a requeued group as a removal, though an
        older group failed its Review gate."""
        gh.group_gate("failure", sha="old")
        gh.runs("success", groups=("cancelled", "cancelled"), shas=("group", "old"))
        gh.removed(at="2026-01-01T13:00:00Z")
        assert gh.run() == ["queue 9"]

    def test_should_name_the_failed_run_of_the_newest_group(self, gh: Harness) -> None:
        gh.runs("success", groups=("cancelled", "failure"), shas=("group", "old"))
        gh.removed(at="2026-01-01T13:00:00Z")
        assert gh.run() == ["queue 9"]

    def test_should_report_a_queue_removal_without_a_merge_group_run(
        self, gh: Harness
    ) -> None:
        gh.runs("success")
        gh.removed(at="2026-01-01T13:00:00Z")
        assert gh.run() == ["queue"]

    def test_should_ignore_a_pull_request_enqueued_after_a_removal(
        self, gh: Harness
    ) -> None:
        gh.runs("success", groups=("failure",))
        gh.enqueued()
        assert gh.run() == []

    def test_should_ignore_a_queue_removal_before_the_head_commit(
        self, gh: Harness
    ) -> None:
        gh.runs("success", groups=("failure",))
        gh.removed(at="2026-01-01T11:00:00Z")
        assert gh.run() == []

    def test_should_report_a_queue_removal_by_a_bot(self, gh: Harness) -> None:
        gh.runs("success", groups=("failure",))
        gh.removed(at="2026-01-01T13:00:00Z", reason="manual")
        assert gh.run()[0].startswith("queue")

    def test_should_ignore_a_queue_removal_by_a_person(self, gh: Harness) -> None:
        gh.runs("success", groups=("failure",))
        gh.removed(at="2026-01-01T13:00:00Z", reason="manual", actor="User")
        assert gh.run() == []

    def test_should_ignore_a_queue_removal_for_another_reason(
        self, gh: Harness
    ) -> None:
        gh.runs("success", groups=("failure",))
        gh.removed(at="2026-01-01T13:00:00Z", reason="merged")
        assert gh.run() == []

    def test_should_report_threads_that_need_action(self, gh: Harness) -> None:
        gh.threads(count=2)
        assert gh.run() == ["threads 2"]

    def test_should_report_review_bodies_that_need_action(self, gh: Harness) -> None:
        gh.reviews(count=2)
        assert gh.run() == review_lines(1, 2)

    def test_should_report_findings_outside_the_diff(self, gh: Harness) -> None:
        gh.comments(outside=True)
        assert gh.run() == ["outside-diff"]

    def test_should_report_every_kind_of_work_in_order(self, gh: Harness) -> None:
        gh.pull(state="dirty")
        gh.runs("failure", groups=("failure",))
        gh.codeql(3)
        gh.removed(at="2026-01-01T13:00:00Z")
        gh.threads(count=1)
        gh.reviews(count=1)
        gh.comments(outside=True)
        assert gh.run() == [
            "conflict",
            "ci 1 2",
            "codeql a.go:3 go/x Bad cast.",
            "queue 9",
            "threads 1",
            f"review 1 {COMMITTED} u1",
            "outside-diff",
        ]
