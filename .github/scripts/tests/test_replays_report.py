#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import shutil
import subprocess
import sys
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from typing import Any

import pytest

from dispatch_agents import agent_fields
from linear_app import LINEAR_URL
from replays_report import Invalid, main, parse

GROUP = "0190a000-0000-7000-8000-000000000001"
ERROR = "0190a000-0000-7000-8000-000000000002"
SESSION = "0190a000-0000-7000-8000-000000000003"
GROUP_URL = f"https://us.posthog.com/api/projects/621680/vision/groups/{GROUP}/"
ERROR_URL = f"https://us.posthog.com/project/621680/error-tracking/{ERROR}"
RECORDING_URL = f"https://us.posthog.com/project/621680/replay/{SESSION}?t=132"
CAUSE = "console/src/task/Dialog.tsx:132"
DESCRIPTION = """## Problem

The Core stops when a task starts.

## Reproduce

TODO: owner to fill

## Done when

- [ ] A spec fails before the fix."""

LABELS = [
    {"id": "bug", "name": "Bug", "parent": {"name": "Type"}},
    {"id": "console", "name": "Console", "parent": {"name": "Package"}},
    {"id": "tasks", "name": "Tasks", "parent": {"name": "Area"}},
    {"id": "ready", "name": "agent-ready", "parent": None},
]

# Encrypts a report to the test key and sets it as REPORT.
Encrypt = Callable[[str], None]


def problem(**fields: Any) -> dict[str, Any]:
    return {
        "groups": [GROUP],
        "error_issues": [ERROR],
        "title": "Fix the Core stopping when a task starts",
        "package": "Console",
        "area": "Tasks",
        "description": DESCRIPTION,
        "recordings": [{"session": SESSION, "second": 132}],
        "agent_ready": True,
        "cause": CAUSE,
        **fields,
    }


def report(*problems: dict[str, Any], checked: int = 3) -> str:
    return json.dumps({"checked": checked, "problems": list(problems)})


class TestParse:
    """Tests for reading the agent's report."""

    def test_should_build_the_source_and_recording_urls_from_ids(self) -> None:
        """Should key each problem by URLs built from PostHog's IDs."""
        parsed = parse(report(problem()))
        assert parsed.checked == 3
        assert parsed.rejected == []
        [p] = parsed.problems
        assert [s.url for s in p.sources] == [GROUP_URL, ERROR_URL]
        assert p.recordings == (RECORDING_URL,)
        assert p.agent_ready
        assert p.cause == CAUSE

    def test_should_drop_the_cause_of_a_problem_that_is_not_agent_ready(self) -> None:
        """Should give no cause to a problem no agent starts on."""
        [p] = parse(report(problem(agent_ready=False))).problems
        assert p.cause is None

    def test_should_read_a_report_in_a_json_fence(self) -> None:
        """Should accept the fence a model often wraps JSON in."""
        parsed = parse(f"```json\n{report(problem())}\n```")
        assert len(parsed.problems) == 1

    @pytest.mark.parametrize(
        ("fields", "reason"),
        [
            ({"groups": [], "error_issues": []}, "names no group"),
            ({"groups": ["../../teams"]}, "groups is not a list of PostHog IDs"),
            ({"title": "Fix a@b.com login"}, "title holds an email address"),
            ({"description": "## Problem\n\nIt broke."}, "has no ## Reproduce"),
            ({"recordings": []}, "has no recording"),
            ({"recordings": [{"session": SESSION, "second": "1"}]}, "has no second"),
            ({"agent_ready": "yes"}, "agent_ready is not a boolean"),
            ({"cause": None}, "has no cause at path:line"),
            ({"cause": "the task dialog"}, "has no cause at path:line"),
        ],
    )
    def test_should_reject_a_problem_that_breaks_the_format(
        self, fields: dict[str, Any], reason: str
    ) -> None:
        """Should keep the other problems and give a reason that quotes nothing."""
        parsed = parse(report(problem(**fields), problem(groups=[], error_issues=[])))
        assert parsed.problems == []
        assert reason in parsed.rejected[0]
        assert "a@b.com" not in parsed.rejected[0]

    def test_should_reject_a_problem_that_reuses_a_source(self) -> None:
        """Should keep one problem per source, so a pass files one issue for it."""
        parsed = parse(report(problem(), problem(error_issues=[])))
        assert len(parsed.problems) == 1
        assert parsed.rejected == ["problem 2: a source is in an earlier problem"]

    @pytest.mark.parametrize("text", ["", "No problems.", "[]", '{"problems": []}'])
    def test_should_fail_a_report_it_cannot_read(self, text: str) -> None:
        """Should not count an unreadable report as a clean week."""
        with pytest.raises(Invalid):
            parse(text)


class FakeLinear:
    """Answers the Linear requests of a pass and records the mutations."""

    def __init__(self, linked: dict[str, list[dict[str, Any]]] | None = None) -> None:
        self.linked = linked or {}
        self.sent: list[tuple[str, dict[str, Any]]] = []
        self.created: list[dict[str, Any]] = []
        self.attached: list[dict[str, Any]] = []
        self.comments: list[dict[str, Any]] = []
        self.labels = LABELS
        self.fail = False

    def __call__(
        self, url: str, payload: dict[str, Any], headers: dict[str, str]
    ) -> bytes:
        self.sent.append((url, payload))
        if url != LINEAR_URL:
            return b""
        if self.fail:
            raise OSError("HTTP Error 401: Unauthorized")
        assert headers == {"Authorization": "Bearer tok"}
        query, variables = payload["query"], payload["variables"]
        data: dict[str, Any]
        if "issueLabels" in query:
            data = {"issueLabels": {"nodes": self.labels}}
        elif "attachmentsForURL" in query:
            issues = self.linked.get(variables["url"], [])
            nodes = [{"issue": i} for i in issues]
            data = {"attachmentsForURL": {"nodes": nodes}}
        elif "teams" in query:
            data = {"teams": {"nodes": [{"id": "team"}]}}
        elif "issueCreate" in query:
            self.created.append(variables["input"])
            n = len(self.created)
            issue = {"id": f"new-{n}", "url": f"https://linear.app/x/issue/SY-{n}"}
            data = {"issueCreate": {"issue": issue}}
        elif "attachmentCreate" in query:
            self.attached.append(variables["input"])
            data = {"attachmentCreate": {"success": True}}
        else:
            self.comments.append(variables["input"])
            data = {"commentCreate": {"success": True}}
        return json.dumps({"data": data}).encode()

    def slack(self) -> list[str]:
        return [p["text"] for url, p in self.sent if url == "https://slack"]


def issue(identifier: str, state: str) -> dict[str, Any]:
    url = f"https://linear.app/x/issue/{identifier}"
    return {
        "id": identifier,
        "identifier": identifier,
        "url": url,
        "state": {"type": state},
    }


@contextmanager
def open_token() -> Iterator[str]:
    yield "tok"


@pytest.mark.skipif(shutil.which("gpg") is None, reason="needs gpg")
@pytest.mark.skipif(sys.platform == "win32", reason="needs a POSIX /tmp")
class TestMain:
    """Tests a pass end to end: decrypt, parse, and act in a fake Linear."""

    @pytest.fixture
    def encrypt(
        self, monkeypatch: pytest.MonkeyPatch, key: tuple[list[str], str]
    ) -> Encrypt:
        gpg, private = key
        monkeypatch.setenv("REPORT_PRIVATE_KEY", private)
        monkeypatch.setenv("SLACK_WEBHOOK_URL", "https://slack")
        monkeypatch.setenv("RUN_URL", "https://run")

        def encrypt(text: str) -> None:
            cmd = [*gpg, "--armor", "--trust-model", "always", "--encrypt", "-r"]
            armor = subprocess.check_output(
                [*cmd, "report@example.com"], input=text, text=True
            )
            monkeypatch.setenv("REPORT", armor)

        return encrypt

    def test_should_file_a_new_problem_with_its_labels_and_links(
        self, encrypt: Encrypt, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should file one issue, attach each source, and print counts only."""
        encrypt(report(problem()))
        linear = FakeLinear()
        assert main([], linear, open_token) == 0
        [created] = linear.created
        assert created["teamId"] == "team"
        assert created["labelIds"] == ["bug", "console", "tasks", "ready"]
        assert created["description"].startswith(DESCRIPTION)
        assert f"- {RECORDING_URL}" in created["description"]
        assert agent_fields(created["description"]) == {"Cause": CAUSE}
        assert [a["url"] for a in linear.attached] == [GROUP_URL, ERROR_URL]
        assert {a["issueId"] for a in linear.attached} == {"new-1"}
        assert linear.slack() == [
            "Weekly recording triage: 3 checked, 1 new, 0 seen again, 0 declined, "
            "0 rejected.\nhttps://linear.app/x/issue/SY-1"
        ]
        out = capsys.readouterr().out
        assert "Core" not in out
        assert "file: 1" in out

    def test_should_comment_on_the_open_issue_that_links_a_source(
        self, encrypt: Encrypt
    ) -> None:
        """Should file no copy and add this week's recordings to the open issue."""
        encrypt(report(problem()))
        linear = FakeLinear({ERROR_URL: [issue("SY-7", "started")]})
        assert main([], linear, open_token) == 0
        assert linear.created == []
        assert {a["issueId"] for a in linear.attached} == {"SY-7"}
        [note] = linear.comments
        assert note["issueId"] == "SY-7"
        assert RECORDING_URL in note["body"]

    def test_should_skip_a_problem_that_someone_declined(
        self, encrypt: Encrypt
    ) -> None:
        """Should not file a canceled problem again each week."""
        encrypt(report(problem()))
        linear = FakeLinear({GROUP_URL: [issue("SY-7", "canceled")]})
        assert main([], linear, open_token) == 0
        assert linear.created == linear.attached == linear.comments == []
        assert "1 declined" in linear.slack()[0]

    def test_should_give_no_agent_section_to_a_problem_that_is_not_agent_ready(
        self, encrypt: Encrypt
    ) -> None:
        """Should file an issue that the dispatcher does not start an agent on."""
        encrypt(report(problem(agent_ready=False)))
        linear = FakeLinear()
        assert main([], linear, open_token) == 0
        [created] = linear.created
        assert created["labelIds"] == ["bug", "console", "tasks"]
        assert agent_fields(created["description"]) == {}

    def test_should_file_again_after_a_completed_issue(self, encrypt: Encrypt) -> None:
        """Should file a new issue that names the completed one."""
        encrypt(report(problem()))
        linear = FakeLinear({GROUP_URL: [issue("SY-7", "completed")]})
        assert main([], linear, open_token) == 0
        [created] = linear.created
        assert (
            "Seen again after https://linear.app/x/issue/SY-7 closed."
            in (created["description"])
        )

    def test_should_reject_a_package_that_is_not_a_label(
        self, encrypt: Encrypt, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should file nothing for a problem with an unknown package."""
        encrypt(report(problem(groups=[], error_issues=[]), problem(package="Toaster")))
        linear = FakeLinear()
        assert main([], linear, open_token) == 0
        assert linear.created == []
        assert "2 rejected" in linear.slack()[0]
        out = capsys.readouterr().out
        assert "Rejected problem 2: the package is not a Package label" in out
        assert "Toaster" not in out

    def test_should_fail_when_linear_has_no_bug_label(self, encrypt: Encrypt) -> None:
        """Should stop before it files an issue with no Type label."""
        encrypt(report(problem()))
        linear = FakeLinear()
        linear.labels = LABELS[1:]
        with pytest.raises(RuntimeError, match="no Type/Bug"):
            main([], linear, open_token)
        assert linear.created == []
        assert linear.slack() == [
            "Weekly recording triage failed to update Linear: https://run"
        ]

    def test_should_file_one_unlabeled_issue_on_a_dry_run(
        self, encrypt: Encrypt
    ) -> None:
        """Should list what a real pass would do and change nothing else."""
        encrypt(report(problem(), problem(groups=[], error_issues=[])))
        linear = FakeLinear()
        assert main(["--dry-run"], linear, open_token) == 0
        [created] = linear.created
        assert created["labelIds"] == []
        assert (
            "# File: Fix the Core stopping when a task starts"
            in (created["description"])
        )
        assert "Rejected problem 2" in created["description"]
        assert linear.attached == linear.comments == []
        assert linear.slack()[0].startswith("Weekly recording triage dry run:")

    def test_should_tell_slack_and_fail_when_the_report_is_not_json(
        self, encrypt: Encrypt, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should post the run link and keep the report out of the log."""
        encrypt("The Core crashed for a@b.com.")
        linear = FakeLinear()
        assert main([], linear, open_token) == 1
        assert linear.slack() == [
            "Weekly recording triage failed: the report is not JSON. https://run"
        ]
        assert "a@b.com" not in capsys.readouterr().err

    def test_should_tell_slack_and_raise_when_linear_fails(
        self, encrypt: Encrypt
    ) -> None:
        """Should post the run link, since the log holds no problem."""
        encrypt(report(problem()))
        linear = FakeLinear()
        linear.fail = True
        with pytest.raises(OSError, match="401"):
            main([], linear, open_token)
        assert linear.slack() == [
            "Weekly recording triage failed to update Linear: https://run"
        ]
