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
import shutil
import subprocess
import sys
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Any

import pytest

from dispatch_agents import agent_fields
from linear_app import LINEAR_URL
from replays_report import Invalid, main, parse

PROMPT = Path(__file__).resolve().parents[2] / "agents" / "replays.md"
GROUP = "0190a000-0000-7000-8000-000000000001"
ERROR = "0190a000-0000-7000-8000-000000000002"
SESSION = "0190a000-0000-7000-8000-000000000003"
OTHER = "0190a000-0000-7000-8000-000000000005"
GROUP_URL = f"https://us.posthog.com/api/projects/621680/vision/groups/{GROUP}/"
OTHER_URL = f"https://us.posthog.com/api/projects/621680/vision/groups/{OTHER}/"
ERROR_URL = f"https://us.posthog.com/project/621680/error-tracking/{ERROR}"
RECORDING_URL = f"https://us.posthog.com/project/621680/replay/{SESSION}?t=132"
CAUSE = "console/src/task/Dialog.tsx:132"
DESCRIPTION = """## Problem

The Core stops when a task starts.

## Reproduce

TODO: owner to fill

## Done when

- [ ] A spec fails before the fix."""

LABELS: list[dict[str, Any]] = [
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
        "agent_fixable": True,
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
        assert p.cause == CAUSE

    def test_should_drop_the_cause_of_a_problem_that_no_agent_can_fix(self) -> None:
        """Should give no cause to a problem no agent starts on."""
        [p] = parse(report(problem(agent_fixable=False))).problems
        assert p.cause is None

    def test_should_read_a_report_in_a_json_fence(self) -> None:
        """Should accept the fence a model often wraps JSON in."""
        parsed = parse(f"```json\n{report(problem())}\n```")
        assert len(parsed.problems) == 1

    @pytest.mark.parametrize(
        "wrap",
        [
            "I checked each group.\n\n```json\n{}\n```\n\nDone.",
            "Report:\n```\n{}\n```",
            "Here is the report: {}",
            "{}\n\nAll recordings read.",
            "A note with {{ braces }}.\n{}",
            'The error was {{"code": 1}}.\n{}',
            '{}\n\nAn event:\n```json\n{{"type": "crash"}}\n```',
        ],
    )
    def test_should_read_a_report_with_prose_around_it(self, wrap: str) -> None:
        """Should find the JSON when the model writes text and other JSON around it."""
        parsed = parse(wrap.format(report(problem())))
        assert len(parsed.problems) == 1

    def test_should_not_read_a_problem_of_a_cut_report_as_the_report(self) -> None:
        """Should name a report cut after a whole problem as JSON that does not parse,
        not take the problem object as the report."""
        text = report(problem(), problem(groups=[OTHER], error_issues=[]))
        cut = text[: text.rindex('"groups"')]
        with pytest.raises(Invalid, match="JSON that does not parse"):
            parse(cut)

    @pytest.mark.parametrize(
        ("text", "reason"),
        [
            ("", "the report is empty"),
            ("  \n", "the report is empty"),
            ("No recording read.", "the report is prose with no JSON (18 chars)"),
            ('{"checked": 3, "problems": [', "JSON that does not parse (28 chars)"),
        ],
    )
    def test_should_tell_why_a_report_has_no_json(self, text: str, reason: str) -> None:
        """Should tell an empty report from prose and from cut JSON, and quote none of
        it."""
        with pytest.raises(Invalid, match=re.escape(reason)):
            parse(text)

    def test_should_read_the_example_report_of_the_prompt(self) -> None:
        """Should accept each field that the agent's prompt shows."""
        text = PROMPT.read_text(encoding="utf-8")
        example = re.search(r"^```json\n.*?^```$", text, re.MULTILINE | re.DOTALL)
        assert example is not None
        parsed = parse(example[0])
        assert parsed.rejected == []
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
            ({"agent_fixable": "yes"}, "agent_fixable is not a boolean"),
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

    def test_should_accept_a_package_version_and_reject_an_email_address(
        self,
    ) -> None:
        """Should tell a version such as pkg@0.46.2 from an address."""
        versions = "Seen on @synnaxlabs/pluto@0.46.2 and console@0.47.0."
        description = DESCRIPTION.replace("a task starts.", versions)
        address = DESCRIPTION.replace("a task starts.", "pat@mail.example.com")
        parsed = parse(
            report(
                problem(description=description),
                problem(groups=[OTHER], error_issues=[], description=address),
            )
        )
        assert [p.description for p in parsed.problems] == [description]
        assert parsed.rejected == ["problem 2: description holds an email address"]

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


# The Linear requests of a pass, by a word in each query.
KINDS = (
    "issueLabels",
    "attachmentsForURL",
    "issues(",
    "teams",
    "issueCreate",
    "attachmentCreate",
    "commentCreate",
)


class FakeLinear:
    """Answers the Linear requests of a pass and records the mutations."""

    def __init__(self, linked: dict[str, list[dict[str, Any]]] | None = None) -> None:
        self.linked = linked or {}
        self.sent: list[tuple[str, dict[str, Any]]] = []
        self.issues: dict[str, dict[str, str]] = {}
        self.created: list[dict[str, Any]] = []
        self.attached: list[dict[str, Any]] = []
        self.comments: list[dict[str, Any]] = []
        self.labels = LABELS
        self.fail = False
        # For each kind of request, how its next calls time out: "before" Linear acts on
        # the call, or "after".
        self.timeouts: dict[str, list[str]] = {}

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
        kind = next(k for k in KINDS if k in query)
        timeouts = self.timeouts.get(kind)
        timeout = timeouts.pop(0) if timeouts else None
        if timeout == "before":
            raise TimeoutError("timed out")
        answer = self.answer(kind, variables)
        if timeout == "after":
            raise TimeoutError("timed out")
        return json.dumps(answer).encode()

    def answer(self, kind: str, variables: dict[str, Any]) -> dict[str, Any]:
        if kind == "issueLabels":
            return {"data": {"issueLabels": {"nodes": self.labels}}}
        if kind == "attachmentsForURL":
            nodes = [{"issue": i} for i in self.linked.get(variables["url"], [])]
            return {"data": {"attachmentsForURL": {"nodes": nodes}}}
        if kind == "issues(":
            found = self.issues.get(variables["id"])
            return {"data": {"issues": {"nodes": [found] if found else []}}}
        if kind == "teams":
            return {"data": {"teams": {"nodes": [{"id": "team"}]}}}
        if kind == "issueCreate":
            new = variables["input"]
            key = new.get("id", f"new-{len(self.created) + 1}")
            if key in self.issues:
                return {"errors": [{"extensions": {"code": "INVALID_INPUT"}}]}
            self.created.append(new)
            url = f"https://linear.app/x/issue/SY-{len(self.created)}"
            self.issues[key] = {"id": key, "url": url}
            return {"data": {"issueCreate": {"issue": self.issues[key]}}}
        if kind == "attachmentCreate":
            self.attached.append(variables["input"])
            return {"data": {"attachmentCreate": {"success": True}}}
        self.comments.append(variables["input"])
        return {"data": {"commentCreate": {"success": True}}}

    def slack(self) -> list[str]:
        return [p["text"] for url, p in self.sent if url == "https://slack"]

    def kinds(self) -> set[str]:
        queries = [p["query"] for url, p in self.sent if url == LINEAR_URL]
        return {next(k for k in KINDS if k in q) for q in queries}


def issue(
    identifier: str, state: str, description: str = "", comments: int = 0
) -> dict[str, Any]:
    url = f"https://linear.app/x/issue/{identifier}"
    return {
        "id": identifier,
        "identifier": identifier,
        "url": url,
        "description": description,
        "state": {"type": state},
        "comments": {"nodes": [{"id": f"c{i}"} for i in range(comments)]},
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
        assert created["labelIds"] == ["bug", "console", "tasks"]
        assert created["description"].startswith(DESCRIPTION)
        assert f"- {RECORDING_URL}" in created["description"]
        assert [a["url"] for a in linear.attached] == [GROUP_URL, ERROR_URL]
        assert {a["issueId"] for a in linear.attached} == {created["id"]}
        assert linear.slack() == [
            "Weekly recording triage: 3 checked, 1 new, 1 to approve for an agent, "
            "0 seen again, 0 declined, 0 rejected, 0 failed.\n"
            "https://linear.app/x/issue/SY-1"
        ]
        out = capsys.readouterr().out
        assert "Core" not in out
        assert "file: 1" in out

    def test_should_leave_the_agent_ready_label_to_a_person(
        self, encrypt: Encrypt
    ) -> None:
        """Should file the cause that the dispatcher reads, but not the label that
        starts an agent, since an agent writes public PRs from the title."""
        encrypt(report(problem()))
        linear = FakeLinear()
        assert main([], linear, open_token) == 0
        [created] = linear.created
        assert "ready" not in created["labelIds"]
        assert agent_fields(created["description"]) == {"Cause": CAUSE}
        assert "then add the `agent-ready` label" in created["description"]

    def test_should_not_need_an_agent_ready_label_in_linear(
        self, encrypt: Encrypt
    ) -> None:
        """Should file the problem, since only a person adds that label."""
        encrypt(report(problem()))
        linear = FakeLinear()
        linear.labels = [label for label in LABELS if label["id"] != "ready"]
        assert main([], linear, open_token) == 0
        assert len(linear.created) == 1

    def test_should_comment_on_the_open_issue_that_links_a_source(
        self, encrypt: Encrypt
    ) -> None:
        """Should file no copy, change no label, and add this week's recordings to the
        open issue."""
        encrypt(report(problem()))
        linear = FakeLinear({ERROR_URL: [issue("SY-7", "started")]})
        assert main([], linear, open_token) == 0
        assert linear.created == []
        assert {a["issueId"] for a in linear.attached} == {"SY-7"}
        [note] = linear.comments
        assert note["issueId"] == "SY-7"
        assert RECORDING_URL in note["body"]
        assert linear.kinds() == {
            "issueLabels",
            "attachmentsForURL",
            "attachmentCreate",
            "commentCreate",
        }

    def test_should_skip_a_problem_that_someone_declined(
        self, encrypt: Encrypt
    ) -> None:
        """Should not file a canceled problem again each week."""
        encrypt(report(problem()))
        linear = FakeLinear({GROUP_URL: [issue("SY-7", "canceled")]})
        assert main([], linear, open_token) == 0
        assert linear.created == linear.attached == linear.comments == []
        assert "1 declined" in linear.slack()[0]

    def test_should_give_no_agent_section_to_a_problem_that_no_agent_can_fix(
        self, encrypt: Encrypt
    ) -> None:
        """Should file an issue that the dispatcher does not start an agent on."""
        encrypt(report(problem(agent_fixable=False)))
        linear = FakeLinear()
        assert main([], linear, open_token) == 0
        [created] = linear.created
        assert created["labelIds"] == ["bug", "console", "tasks"]
        assert agent_fields(created["description"]) == {}
        assert "agent-ready" not in created["description"]
        assert "0 to approve for an agent" in linear.slack()[0]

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
        assert "To approve for an agent: 1." in created["description"]
        assert linear.attached == linear.comments == []
        assert linear.slack()[0].startswith("Weekly recording triage dry run:")
        assert "1 to approve for an agent" in linear.slack()[0]

    def test_should_tell_slack_and_fail_when_the_report_is_not_json(
        self, encrypt: Encrypt, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should post the run link and keep the report out of the log."""
        encrypt("The Core crashed for a@b.com.")
        linear = FakeLinear()
        assert main([], linear, open_token) == 1
        assert linear.slack() == [
            "Weekly recording triage failed: the report is prose with no JSON (29"
            " chars). https://run"
        ]
        assert "a@b.com" not in capsys.readouterr().err

    def test_should_tell_slack_when_the_report_is_empty(self, encrypt: Encrypt) -> None:
        """Should tell an empty final message from a bad one."""
        encrypt("")
        linear = FakeLinear()
        assert main([], linear, open_token) == 1
        assert linear.slack() == [
            "Weekly recording triage failed: the report is empty. https://run"
        ]

    def test_should_tell_slack_when_the_agent_gave_no_report(
        self, encrypt: Encrypt, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should name an agent run with no output, not a report that fails to
        decrypt."""
        monkeypatch.setenv("REPORT", "")
        linear = FakeLinear()
        assert main([], linear, open_token) == 1
        assert linear.slack() == [
            "Weekly recording triage failed: the agent run gave no report. https://run"
        ]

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

    def test_should_find_the_issue_when_its_create_times_out(
        self, encrypt: Encrypt
    ) -> None:
        """Should link the issue that Linear filed, and file no copy."""
        encrypt(report(problem()))
        linear = FakeLinear()
        linear.timeouts = {"issueCreate": ["after"], "attachmentCreate": ["before"]}
        slept: list[float] = []
        assert main([], linear, open_token, slept.append) == 0
        [created] = linear.created
        assert {a["issueId"] for a in linear.attached} == {created["id"]}
        assert {a["url"] for a in linear.attached} == {GROUP_URL, ERROR_URL}
        assert slept == [2, 4]
        assert "1 new" in linear.slack()[0]

    def test_should_go_on_and_name_an_issue_left_without_links(
        self, encrypt: Encrypt, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should file the other problems, and keep the issue URL out of the log."""
        encrypt(report(problem(), problem(groups=[OTHER], error_issues=[])))
        linear = FakeLinear()
        linear.timeouts = {"attachmentCreate": ["before"] * 3}
        assert main([], linear, open_token, lambda _: None) == 1
        assert len(linear.created) == 2
        assert linear.slack() == [
            "Weekly recording triage: 3 checked, 1 new, 1 to approve for an agent, "
            "0 seen again, 0 declined, 0 rejected, 1 failed.\n"
            "https://linear.app/x/issue/SY-2\n"
            "Problem 1: Linear filed it without all its links. "
            "https://linear.app/x/issue/SY-1\n"
            "Rerun the failed job to try them again: https://run"
        ]
        out = capsys.readouterr().out
        assert "Failed problem 1: Linear filed it without all its links" in out
        assert "linear.app" not in out

    def test_should_link_the_issue_a_failed_attempt_left_on_a_rerun(
        self, encrypt: Encrypt
    ) -> None:
        """Should find the issue by its ID, since no link leads to it."""
        encrypt(report(problem()))
        linear = FakeLinear()
        linear.timeouts = {"attachmentCreate": ["before"] * 3}
        assert main([], linear, open_token, lambda _: None) == 1
        assert main([], linear, open_token, lambda _: None) == 0
        [created] = linear.created
        assert {a["issueId"] for a in linear.attached} == {created["id"]}
        assert "https://linear.app/x/issue/SY-1" in linear.slack()[1]

    @pytest.mark.parametrize(
        ("done", "approve"),
        [
            (issue("SY-7", "started", description="Filed by: https://run"), 1),
            (issue("SY-7", "started", comments=1), 0),
        ],
    )
    def test_should_only_link_an_issue_that_an_earlier_attempt_changed(
        self, encrypt: Encrypt, done: dict[str, Any], approve: int
    ) -> None:
        """Should add the links that the attempt left out, not comment again, and
        count the issue to approve only when the attempt filed it."""
        encrypt(report(problem()))
        linear = FakeLinear({GROUP_URL: [done]})
        assert main([], linear, open_token) == 0
        assert linear.created == linear.comments == []
        assert [(a["issueId"], a["url"]) for a in linear.attached] == [
            ("SY-7", GROUP_URL),
            ("SY-7", ERROR_URL),
        ]
        assert "Done by an earlier attempt of this run: 1." in linear.slack()[0]
        assert f"0 new, {approve} to approve for an agent" in linear.slack()[0]
        _, query = linear.sent[1]
        assert query["variables"]["run"] == "https://run"

    @pytest.mark.parametrize(
        ("timeouts", "linked", "line"),
        [
            (
                {"attachmentsForURL": ["before"]},
                {},
                "Problem 1: Linear failed to find its issue.",
            ),
            (
                {"issueCreate": ["before"] * 3},
                {},
                "Problem 1: Linear failed to file it.",
            ),
            (
                {"commentCreate": ["before"]},
                {GROUP_URL: [issue("SY-7", "started")]},
                "Problem 1: Linear failed to update its issue. "
                "https://linear.app/x/issue/SY-7",
            ),
        ],
    )
    def test_should_report_each_failure_and_go_on(
        self,
        encrypt: Encrypt,
        timeouts: dict[str, list[str]],
        linked: dict[str, list[dict[str, Any]]],
        line: str,
    ) -> None:
        """Should file the next problem and tell Slack what failed."""
        encrypt(report(problem(), problem(groups=[OTHER], error_issues=[])))
        linear = FakeLinear(linked)
        linear.timeouts = timeouts
        assert main([], linear, open_token, lambda _: None) == 1
        lines = linear.slack()[0].split("\n")
        assert line in lines
        assert lines[-1] == "Rerun the failed job to try them again: https://run"
        assert linear.created[-1]["title"] == "Fix the Core stopping when a task starts"
        assert {a["url"] for a in linear.attached} >= {OTHER_URL}
