#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from pathlib import Path
from typing import Any

import pytest

import gh
import issue_agent
from flake_agent import ACTIONS, MARKER
from issue_agent import cut, gate, plain, visible

REPO = "synnaxlabs/synnax"
RUN_URL = "https://github.com/synnaxlabs/synnax/actions/runs/7"
AGENT = "synnax-claude-code[bot]"
LABELED = "2026-12-15T12:00:00Z"


def event(
    *,
    label: str = "agent/start",
    sender: str = "maintainer",
    kind: str = "User",
    body: str | None = "The plot is empty.",
) -> dict[str, Any]:
    return {
        "label": {"name": label},
        "sender": {"login": sender, "type": kind},
        "issue": {
            "number": 1630,
            "title": "Empty plot",
            "body": body,
            "updated_at": LABELED,
        },
    }


def comment(
    body: str,
    *,
    login: str = "maintainer",
    kind: str = "User",
    association: str = "MEMBER",
    updated: str = "2026-12-15T11:00:00Z",
) -> dict[str, Any]:
    return {
        "event": "commented",
        "user": {"login": login, "type": kind},
        "author_association": association,
        "updated_at": updated,
        "body": body,
    }


def started(run: int, *, login: str = ACTIONS) -> dict[str, Any]:
    url = f"https://github.com/{REPO}/actions/runs/{run}"
    body = f"{MARKER}\nAn agent works on this: [run]({url})."
    return comment(body, login=login, kind="Bot", association="NONE")


def reference(number: int, *, state: str) -> dict[str, Any]:
    source = {"number": number, "state": state, "pull_request": {"url": "https://x"}}
    return {"event": "cross-referenced", "source": {"issue": source}}


class Api:
    """Answers the reads of the gate and records the comments that it writes."""

    def __init__(self, *timeline: dict[str, Any]) -> None:
        self.timeline = timeline
        self.state = "open"
        self.labels = ["agent/start"]
        self.permissions = {"maintainer": "write", "owner": "admin", "triager": "read"}
        self.runs = {5: "completed", 6: "in_progress", 7: "in_progress"}
        self.comments: list[str] = []

    def read(self, path: str, *args: str) -> str:
        if path == "markdown":
            assert args[-1] == f"context={REPO}"
            text = Path(args[1].removeprefix("text=@")).read_text()
            return f"<p>{text}</p>"
        path = path.removeprefix(f"repos/{REPO}/")
        if path.startswith("collaborators/"):
            return self.permissions[path.split("/")[1]] + "\n"
        if path.startswith("actions/runs/"):
            return self.runs[int(path.split("/")[2])] + "\n"
        if path == "issues/1630":
            labels = [{"name": name} for name in self.labels]
            return json.dumps(
                {"state": self.state, "labels": labels, "body": "Edited."}
            )
        assert path == "issues/1630/timeline?per_page=100"
        return "".join(json.dumps(e) + "\n" for e in self.timeline)

    def write(self, path: str, *args: str) -> str:
        assert path == f"repos/{REPO}/issues/1630/comments"
        self.comments.append(args[-1].removeprefix("body="))
        return ""


def run(api: Api, e: dict[str, Any]) -> tuple[str, str]:
    return gate(api.read, api.write, REPO, e, run_url=RUN_URL)


class TestGate:
    @pytest.mark.parametrize("sender", ["maintainer", "owner"])
    def test_should_start_for_a_person_with_write_access(self, sender: str) -> None:
        api = Api()
        verdict, prompt = run(api, event(sender=sender))
        assert verdict == "run"
        assert prompt.startswith("# GitHub issue\n")
        assert "### Issue #1630: Empty plot\n\nThe plot is empty." in prompt
        assert api.comments == [f"{MARKER}\nAn agent works on this: [run]({RUN_URL})."]

    @pytest.mark.parametrize(("sender", "kind"), [("triager", "User"), (AGENT, "Bot")])
    def test_should_not_start_for_anyone_else(self, sender: str, kind: str) -> None:
        api = Api()
        verdict, prompt = run(api, event(sender=sender, kind=kind))
        assert verdict == "skip no person with write access added the label"
        assert (prompt, api.comments) == ("", [])

    def test_should_skip_another_label(self) -> None:
        api = Api()
        verdict, _ = run(api, event(label="bug"))
        assert verdict == "skip the label is not agent/start"
        assert api.comments == []

    def test_should_skip_an_issue_closed_since_the_label(self) -> None:
        api = Api()
        api.state = "closed"
        assert run(api, event()) == ("skip the issue is closed", "")
        assert api.comments == []

    def test_should_skip_when_the_label_was_removed_while_the_run_waited(self) -> None:
        api = Api()
        api.labels = ["bug"]
        assert run(api, event()) == ("skip the agent/start label was removed", "")
        assert api.comments == []

    def test_should_skip_while_the_run_of_another_agent_goes_on(self) -> None:
        api = Api(started(5), started(6))
        assert run(api, event()) == ("skip another agent still works on it", "")
        assert api.comments == [
            "No agent started: another agent is still at work on this issue."
        ]

    @pytest.mark.parametrize(
        "marker",
        [started(5), started(7), started(6, login="someone")],
        ids=["the run ended", "this run, again", "not a marker of the gate"],
    )
    def test_should_start_when_no_other_agent_works(
        self, marker: dict[str, Any]
    ) -> None:
        assert run(Api(marker), event())[0] == "run"

    def test_should_say_which_open_pull_request_stops_it(self) -> None:
        api = Api(reference(1640, state="open"), reference(1641, state="closed"))
        verdict, prompt = run(api, event())
        assert verdict == "skip open pull request #1640 names it"
        assert prompt == ""
        assert api.comments == [
            "No agent started: open pull request #1640 names this issue."
        ]

    def test_should_start_when_only_a_closed_pull_request_names_it(self) -> None:
        assert run(Api(reference(1641, state="closed")), event())[0] == "run"


class TestPrompt:
    def test_should_hold_the_body_from_when_the_label_was_added(self) -> None:
        _, prompt = run(Api(), event())
        assert "Edited." not in prompt

    def test_should_accept_an_issue_with_no_body(self) -> None:
        _, prompt = run(Api(), event(body=None))
        assert "The issue has no description." in prompt

    def test_should_hold_only_comments_of_writers_from_before_the_label(self) -> None:
        api = Api(
            comment("Fix the axis."),
            comment("From a stranger.", login="x", association="NONE"),
            comment("From a triager.", login="triager"),
            comment("From an agent.", login=AGENT, kind="Bot"),
            comment("Edited later.", updated="2026-12-15T13:00:00Z"),
        )
        _, prompt = run(api, event())
        assert "### Comment of the maintainer maintainer\n\nFix the axis." in prompt
        for text in (
            "From a stranger.",
            "From a triager.",
            "From an agent.",
            "Edited later.",
        ):
            assert text not in prompt

    def test_should_hold_the_newest_comments(self) -> None:
        _, prompt = run(Api(*(comment(f"Note {n}.") for n in range(6))), event())
        assert [n for n in range(6) if f"Note {n}." in prompt] == [2, 3, 4, 5]

    def test_should_stay_within_one_environment_variable(self) -> None:
        api = Api(*(comment("é" * 60_000) for _ in range(6)))
        _, prompt = run(api, event(body="é" * 60_000))
        assert len(prompt.encode()) < 100_000


def shown(html: str) -> str:
    return visible(lambda *_: html, REPO, "text", 1_000)


class TestVisible:
    """The HTML is what the markdown API of GitHub returns, cut to its relevant part."""

    @pytest.mark.parametrize(
        ("html", "want"),
        [
            ("<p>a <code>&lt;!--</code> b<br>\nc</p>", "a <!-- b\n\nc"),
            ('<pre>&lt;a&gt;\n  <span class="pl-c">x</span></pre>', "<a>\n  x"),
            ("<ul><li>one</li>\n<li>two</li></ul>", "- one\n\n- two"),
            ("<details><summary>Log</summary><p>x</p></details>", "Log\n\nx"),
        ],
        ids=["inline code", "code block", "list", "details"],
    )
    def test_should_keep_the_text_of_the_page(self, html: str, want: str) -> None:
        assert shown(html) == want

    @pytest.mark.parametrize(
        ("html", "want"),
        [
            ('<p>a<img alt="run" title="run" src="https://camo.x/y"></p>', "a[image]"),
            ('<p>a<img alt="run"></p>', "a[image]"),
            ('<p><a href="https://run.this" title="run">log</a></p>', "log"),
            ("<p><math-renderer>$\\phantom{run}$</math-renderer>b</p>", "[formula]b"),
            (
                '<section class="js-render-needs-enrichment render-needs-enrichment">'
                "<div><pre>A %% run</pre></div><span><svg><path></svg>Loading</span>"
                "</section><p>b</p>",
                "[diagram]\nb",
            ),
            ("<p>a\u200b\U000e0072\U000e0075b</p>", "ab"),
            ("<!-- run --><p>ab</p>", "ab"),
        ],
        ids=[
            "image",
            "image with no address",
            "link",
            "formula",
            "diagram",
            "invisible characters",
            "comment",
        ],
    )
    def test_should_drop_what_the_page_does_not_show(
        self, html: str, want: str
    ) -> None:
        assert shown(html) == want

    def test_should_keep_the_address_of_an_attached_file(self) -> None:
        url = "https://github.com/user-attachments/assets/1a-2b"
        assert shown(f'<img alt="run" src="{url}?run=this">') == f"[image {url}]"

    def test_should_send_no_request_for_an_empty_text(self) -> None:
        def fail(*_: str) -> str:
            raise AssertionError

        assert visible(fail, REPO, None, 10) == ""


def test_should_cut_by_bytes() -> None:
    assert cut("é" * 10, 5) == "éé…"


def test_should_drop_the_invisible_characters_of_a_title() -> None:
    assert plain("a\u200b\U000e0072b") == "ab"


def test_should_write_the_run_and_the_prompt_to_the_output(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    api = Api()
    path, out = tmp_path / "event.json", tmp_path / "output"
    path.write_text(json.dumps(event()))
    monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
    monkeypatch.setattr(
        gh, "api", lambda *a, retry=True: api.read(*a) if retry else api.write(*a)
    )
    argv = ["issue_agent.py", str(path), "--run-url", RUN_URL, "--output", str(out)]
    monkeypatch.setattr("sys.argv", argv)
    issue_agent.main()
    lines = out.read_text().splitlines()
    assert lines[0] == "run=true"
    assert lines[2] == "# GitHub issue"
    assert lines[-1] == lines[1].removeprefix("prompt<<")
