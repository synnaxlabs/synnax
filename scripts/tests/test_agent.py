#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import base64
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
from collections.abc import Iterator
from dataclasses import dataclass
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeBlob, FakeGH, git, write_stub, write_stubs

from agent.agent import (
    APPLY,
    HUMAN,
    LIMITED,
    MAX_RESUMES,
    PERMISSIONS,
    REJECTED,
    App,
    Options,
    agent_command,
    branch_name,
    default_title,
    gh_auth,
    git_auth,
    held_note,
    instructions,
    keep_token,
    main,
    parse,
    private_env,
    render_body,
    run_agent,
    run_cli,
    skill_prompt,
    upload,
)

TEMPLATE = """## Linear issue

<!-- Edit the link below with the proper issue number and link -->

[SY-####](<>)

## Description

<!-- What changed and why. -->

## Performance

<!-- The measured cost. -->

## Review tier

<!-- Add one label. -->
"""


class TestParse:
    """Tests for parsing the command line."""

    def test_should_take_the_agent_from_the_environment(self) -> None:
        opts = parse(["--prompt", "fix it"], env={"AGENT_DEFAULT": "codex"})
        assert opts.agent == "codex"
        assert opts.output == "pr"

    def test_should_prefer_the_flag_to_the_environment(self) -> None:
        opts = parse(
            ["--prompt", "x", "--agent", "claude"], env={"AGENT_DEFAULT": "codex"}
        )
        assert opts.agent == "claude"

    def test_should_give_claude_the_strongest_model_by_default(self) -> None:
        opts = parse(["--prompt", "x", "--agent", "claude"], env={})
        assert opts.model == "claude-opus-5-5"

    def test_should_take_the_claude_model_from_the_environment(self) -> None:
        opts = parse(
            ["--prompt", "x", "--agent", "claude"], env={"AGENT_MODEL": "sonnet"}
        )
        assert opts.model == "sonnet"

    def test_should_prefer_the_model_flag_to_the_environment(self) -> None:
        opts = parse(
            ["--prompt", "x", "--agent", "claude", "--model", "haiku"],
            env={"AGENT_MODEL": "sonnet"},
        )
        assert opts.model == "haiku"

    def test_should_leave_the_codex_model_to_its_login(self) -> None:
        opts = parse(
            ["--prompt", "x", "--agent", "codex"], env={"AGENT_MODEL": "sonnet"}
        )
        assert opts.model is None

    def test_should_reject_a_missing_agent(self) -> None:
        with pytest.raises(SystemExit):
            parse(["--prompt", "x"], env={})

    def test_should_reject_an_app_for_a_private_report(self) -> None:
        argv = ["--prompt", "x", "--agent", "claude", "--output", "report"]
        argv += ["--recipient", "key.asc", "--app", "c", "--app-key-fd", "3"]
        with pytest.raises(SystemExit):
            parse(argv, env={})

    def test_should_reject_a_transcript_without_a_key(self) -> None:
        with pytest.raises(SystemExit):
            parse(["--prompt", "x", "--agent", "claude", "--transcript", "t"], env={})

    def test_should_reject_a_transcript_of_a_private_report(self) -> None:
        argv = ["--prompt", "x", "--agent", "claude", "--output", "report"]
        argv += ["--recipient", "k.asc", "--transcript", "t", "--transcript-key", "k"]
        with pytest.raises(SystemExit):
            parse(argv, env={})

    def test_should_reject_a_comment_without_a_pr(self) -> None:
        with pytest.raises(SystemExit):
            parse(["--prompt", "x", "--agent", "claude", "--output", "comment"], env={})

    def test_should_reject_a_recipient_without_a_report(self) -> None:
        with pytest.raises(SystemExit):
            parse(
                ["--prompt", "x", "--agent", "claude", "--recipient", "k.asc"], env={}
            )

    def test_should_reject_a_turn_limit_for_codex(self) -> None:
        with pytest.raises(SystemExit):
            parse(["--prompt", "x", "--agent", "codex", "--max-turns", "5"], env={})

    def test_should_reject_a_sandbox_for_codex(self) -> None:
        with pytest.raises(SystemExit):
            parse(["--prompt", "x", "--agent", "codex", "--sandbox"], env={})

    def test_should_reject_a_resume_for_codex(self) -> None:
        with pytest.raises(SystemExit):
            parse(
                ["--prompt", "x", "--agent", "codex", "--resume-minutes", "30"], env={}
            )

    def test_should_reject_a_resume_under_a_minute(self) -> None:
        with pytest.raises(SystemExit):
            parse(
                ["--prompt", "x", "--agent", "claude", "--resume-minutes", "0"], env={}
            )

    def test_should_take_a_sandbox_for_claude(self) -> None:
        argv = ["--prompt", "x", "--agent", "claude", "--sandbox"]
        assert parse(argv, env={}).sandbox

    def test_should_take_directories_for_the_sandbox(self, tmp_path: Path) -> None:
        argv = ["--prompt", "x", "--agent", "claude", "--sandbox"]
        argv += ["--add-dir", str(tmp_path / "a"), "--add-dir", str(tmp_path / "b")]
        assert parse(argv, env={}).add_dirs == [tmp_path / "a", tmp_path / "b"]

    def test_should_reject_a_directory_without_the_sandbox(self) -> None:
        with pytest.raises(SystemExit):
            parse(["--prompt", "x", "--agent", "claude", "--add-dir", "d"], env={})

    def test_should_split_labels(self) -> None:
        argv = ["--prompt", "x", "--agent", "claude", "--labels", "a, b,,c"]
        assert parse(argv, env={}).labels == ["a", "b", "c"]

    def test_should_read_a_prompt_file(self, tmp_path: Path) -> None:
        f = tmp_path / "prompt.md"
        f.write_text("  do the thing\n")
        opts = parse(["--prompt-file", str(f), "--agent", "claude"], env={})
        assert opts.prompt == "do the thing"


class TestNames:
    """Tests for branch names and default titles."""

    def test_should_name_the_branch_after_agent_and_title(self) -> None:
        name = branch_name(
            agent="claude", title="SY-12: Fix the flaky Timer spec!", suffix="a1b2c3"
        )
        assert name == "agent/claude/sy-12-fix-the-flaky-timer-a1b2c3"

    def test_should_strip_the_slash_and_truncate_the_title(self) -> None:
        assert default_title("/flake-hunt core\nmore") == "[agent] flake-hunt core"
        assert len(default_title("x" * 200)) == 72


class TestSkillPrompt:
    """Tests for spelling out slash skills for Codex."""

    def test_should_spell_out_a_known_skill(self, tmp_path: Path) -> None:
        skill = tmp_path / ".agents/skills/flake-hunt/SKILL.md"
        skill.parent.mkdir(parents=True)
        skill.write_text("x")
        got = skill_prompt("/flake-hunt core", root=tmp_path)
        assert got == (
            "Follow the instructions in `.agents/skills/flake-hunt/SKILL.md`."
            " Arguments: core"
        )

    def test_should_keep_unknown_skills_and_plain_prompts(self, tmp_path: Path) -> None:
        assert skill_prompt("/nope", root=tmp_path) == "/nope"
        assert skill_prompt("fix it", root=tmp_path) == "fix it"


class TestAgentCommand:
    """Tests for the command line each agent CLI gets."""

    def test_should_build_a_claude_command(self, tmp_path: Path) -> None:
        opts = Options(
            prompt="p", agent="claude", output="pr", model="opus", max_turns=40
        )
        cmd = agent_command(opts, out=tmp_path)
        assert cmd[:2] == ["claude", "-p"]
        assert cmd[cmd.index("--output-format") + 1] == "stream-json"
        assert "p" not in cmd
        assert "--dangerously-skip-permissions" in cmd
        assert cmd[cmd.index("--max-turns") + 1] == "40"
        assert cmd[cmd.index("--model") + 1] == "opus"
        assert "--disallowedTools" not in cmd
        assert "--add-dir" not in cmd
        settings = json.loads(cmd[cmd.index("--settings") + 1])
        assert settings == {"attribution": {"commit": "", "pr": ""}}

    def test_should_pass_the_default_model_to_claude(self, tmp_path: Path) -> None:
        opts = parse(["--prompt", "p", "--agent", "claude"], env={})
        cmd = agent_command(opts, out=tmp_path)
        assert cmd[cmd.index("--model") + 1] == "claude-opus-5-5"

    def test_should_confine_a_sandboxed_claude(self, tmp_path: Path) -> None:
        opts = Options(prompt="p", agent="claude", output="report", sandbox=True)
        cmd = agent_command(opts, out=tmp_path)
        tools = cmd[cmd.index("--disallowedTools") + 1].split(",")
        assert set(tools) == {"Edit", "Write", "NotebookEdit", "WebFetch", "WebSearch"}
        settings = json.loads(cmd[cmd.index("--settings") + 1])
        assert settings["attribution"] == {"commit": "", "pr": ""}
        assert settings["sandbox"] == {
            "enabled": True,
            "failIfUnavailable": True,
            "allowUnsandboxedCommands": False,
            "network": {"strictAllowlist": True, "allowedDomains": []},
            "filesystem": {
                "denyRead": ["/run/docker.sock", "~/.gitconfig", "~/.config/git"]
            },
            "credentials": {
                "envVars": [
                    {"name": "ANTHROPIC_API_KEY", "mode": "deny"},
                    {"name": "ANTHROPIC_AUTH_TOKEN", "mode": "deny"},
                    {"name": "BLOB_READ_WRITE_TOKEN", "mode": "deny"},
                    {"name": "CLAUDE_CODE_OAUTH_TOKEN", "mode": "deny"},
                    {"name": "GH_TOKEN", "mode": "deny"},
                    {"name": "GITHUB_TOKEN", "mode": "deny"},
                    {"name": "SYNNAX_LICENSE_KEY", "mode": "deny"},
                ]
            },
        }
        assert settings["permissions"] == {
            "blockReadsOutsideWorkingDirectories": True,
            "additionalDirectories": [str(tmp_path)],
        }

    def test_should_let_a_sandboxed_claude_read_only_its_directories(
        self, tmp_path: Path
    ) -> None:
        opts = Options(
            prompt="p",
            agent="claude",
            output="report",
            sandbox=True,
            add_dirs=[tmp_path / "posthog"],
        )
        cmd = agent_command(opts, out=tmp_path / "out")
        settings = json.loads(cmd[cmd.index("--settings") + 1])
        dirs = settings["permissions"]["additionalDirectories"]
        assert dirs == [str(tmp_path / "out"), str(tmp_path / "posthog")]
        # An --add-dir directory is a source of skills, which a sandboxed command could
        # write.
        assert "--add-dir" not in cmd

    def test_should_start_and_resume_a_named_claude_session(
        self, tmp_path: Path
    ) -> None:
        opts = Options(prompt="x", agent="claude", output="report")
        start = agent_command(opts, out=tmp_path, session="s")
        assert start[start.index("--session-id") + 1] == "s"
        again = agent_command(opts, out=tmp_path, session="s", resume=True)
        assert again[again.index("--resume") + 1] == "s"
        assert "--session-id" not in again

    def test_should_build_a_codex_command(self, tmp_path: Path) -> None:
        cmd = agent_command(
            Options(prompt="p", agent="codex", output="report"), out=tmp_path
        )
        assert cmd[:2] == ["codex", "exec"]
        assert cmd[-1] == "-"
        assert "--model" not in cmd
        assert cmd[cmd.index("--output-last-message") + 1].endswith("last-message.md")


class TestInstructions:
    """Tests for the delivery instructions given to the agent."""

    def test_should_tell_a_sandboxed_agent_where_to_write(self, tmp_path: Path) -> None:
        data = tmp_path / "data"
        opts = Options(
            prompt="p", agent="claude", output="report", sandbox=True, add_dirs=[data]
        )
        text = instructions(opts, out=tmp_path)
        assert "no network" in text
        assert f"under `{tmp_path}`" in text
        assert f"read only `{tmp_path}`, `{data}`. Name each path in full" in text

    def test_should_commit_to_the_pr_when_commenting(self, tmp_path: Path) -> None:
        text = instructions(
            Options(prompt="p", agent="claude", output="comment", pr=12), out=tmp_path
        )
        assert "it is pushed to the PR" in text
        assert "title.txt" not in text

    def test_should_ask_for_a_title_and_description(self, tmp_path: Path) -> None:
        text = instructions(
            Options(prompt="p", agent="claude", output="pr"), out=tmp_path
        )
        assert "title.txt" in text
        assert "description.md" in text
        assert "performance.md" in text

    def test_should_ask_a_new_pr_for_a_search_by_file(self, tmp_path: Path) -> None:
        opts = Options(prompt="p", agent="claude", output="pr")
        search = '.path == "<file>"'
        assert search in instructions(opts, out=tmp_path)
        opts = Options(prompt="p", agent="claude", output="comment", pr=12)
        assert search not in instructions(opts, out=tmp_path)


class TestRenderBody:
    """Tests for filling the pull request template."""

    def test_should_fill_the_template(self) -> None:
        body = render_body(
            TEMPLATE,
            issue="SY-12",
            description="Fixed it.",
            performance="No runtime code path changes.",
            labels=["bug", "review/bot"],
        )
        assert "<!--" not in body
        assert "[SY-12](https://linear.app/synnax/issue/SY-12)" in body
        assert "## Description\n\nFixed it.\n" in body
        assert "## Performance\n\nNo runtime code path changes.\n" in body
        assert body.endswith("## Review tier\n\n`review/bot`\n")

    def test_should_write_none_without_an_issue(self) -> None:
        assert "## Linear issue\n\nNone\n" in render_body(
            TEMPLATE, issue="", description="d", performance="p", labels=[]
        )

    def test_should_keep_the_performance_text_out_of_the_description(self) -> None:
        body = render_body(
            TEMPLATE,
            issue="",
            description="d\n\n## Performance\n\nSee below.",
            performance="Costs nothing.",
            labels=["review/bot"],
        )
        assert "\n### Performance\n\nSee below.\n" in body
        assert body.endswith(
            "\n## Performance\n\nCosts nothing.\n\n## Review tier\n\n`review/bot`\n"
        )

    @pytest.mark.parametrize(
        ("performance", "section"),
        [
            ("## Performance\n\nCosts nothing.", "Costs nothing."),
            (
                "# Cost\n\nNone.\n\n## Memory\n\nNone.",
                "### Cost\n\nNone.\n\n### Memory",
            ),
            ("### Cost\n\nNone.", "### Cost\n\nNone."),
            ("## Performance impact\n\nNone.", "### Performance impact\n\nNone."),
        ],
    )
    def test_should_keep_a_heading_from_ending_the_performance_section(
        self, performance: str, section: str
    ) -> None:
        body = render_body(
            TEMPLATE, issue="", description="d", performance=performance, labels=[]
        )
        assert f"\n## Performance\n\n{section}\n" in body

    @pytest.mark.parametrize(
        ("description", "section"),
        [
            ("Fixed it.\n\n## Why\n\nIt broke.", "Fixed it.\n\n### Why\n\nIt broke."),
            ("# Summary\n\nFixed it.", "### Summary\n\nFixed it."),
            (
                "## Linear issue\n\n[SY-1](<>)\n\n## Description\n\nFixed it.",
                "Fixed it.",
            ),
            ("## Description\n\nFixed it.", "Fixed it."),
            ("```sh\n# a comment\n```", "```sh\n# a comment\n```"),
        ],
    )
    def test_should_keep_a_heading_from_ending_the_description_section(
        self, description: str, section: str
    ) -> None:
        body = render_body(
            TEMPLATE, issue="", description=description, performance="p", labels=[]
        )
        assert f"\n## Description\n\n{section}\n\n## Performance\n" in body
        assert len(re.findall(r"^## Linear issue$", body, flags=re.MULTILINE)) == 1

    def test_should_keep_the_sections_an_agent_adds_to_a_copied_template(
        self,
    ) -> None:
        body = render_body(
            TEMPLATE,
            issue="",
            description=(
                "## Description\n\nFixed it.\n\n## Performance\n\n```sh\n"
                "# run the bench\n```\n\nFast.\n\n## Notes\n\nA note.\n\n"
                "## Review tier\n\n`review/bot`\n\n## Test plan\n\nRan it."
            ),
            performance="",
            labels=[],
        )
        assert (
            "## Description\n\nFixed it.\n\n### Notes\n\nA note.\n\n### Test plan"
            "\n\nRan it.\n\n## Performance\n\n```sh\n# run the bench\n```\n\nFast.\n"
        ) in body

    def test_should_keep_a_linear_issue_heading_with_no_description_after_it(
        self,
    ) -> None:
        body = render_body(
            TEMPLATE,
            issue="",
            description="## Linear issue\n\nSY-1\n\nFixed it.",
            performance="p",
            labels=[],
            extra="Agent: claude.",
        )
        assert "### Linear issue\n\nSY-1\n\nFixed it.\n\nAgent: claude.\n" in body

    @pytest.mark.parametrize(
        ("performance", "section"), [("", "Fast."), ("Measured.", "Measured.")]
    )
    def test_should_take_the_sections_of_a_copied_template(
        self, performance: str, section: str
    ) -> None:
        body = render_body(
            TEMPLATE,
            issue="SY-1",
            description=(
                "## Linear issue\n\nNone\n\n## Description\n\nFixed it.\n\n"
                "## Performance\n\nFast.\n\n## Review tier\n\n`review/bot`"
            ),
            performance=performance,
            labels=["review/bot"],
            extra="![shot](u)\n\nAgent: claude.",
        )
        assert body.endswith(
            "## Description\n\nFixed it.\n\n![shot](u)\n\nAgent: claude.\n\n"
            f"## Performance\n\n{section}\n\n## Review tier\n\n`review/bot`\n"
        )
        assert "### " not in body


@pytest.fixture(autouse=True)
def no_job_log(monkeypatch: pytest.MonkeyPatch) -> None:
    """Keeps the wrapper from reading the deadline of a job that runs the tests, and
    from writing to its step summary."""
    monkeypatch.delenv("AGENT_DEADLINE", raising=False)
    monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)


@pytest.fixture
def blob() -> Iterator[FakeBlob]:
    blob = FakeBlob()
    yield blob
    blob.close()


FAKE_AGENT = """#!/usr/bin/env python3
import json, os, pathlib
out = pathlib.Path(os.environ["AGENT_OUT_DIR"])
pathlib.Path("fixed.txt").write_text("fixed")
(out / "title.txt").write_text("SY-1: Fix the thing")
(out / "performance.md").write_text("Costs nothing.")
(out / "issue.txt").write_text("SY-1")
(out / "labels.txt").write_text("review/bot")
(out / "images" / "shot.png").write_bytes(b"png")
print(json.dumps({"type": "result", "is_error": False, "result": "Done."}))
"""


@pytest.fixture
def repo(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    """A clean repository with the PR template, as the working directory."""
    root = tmp_path / "repo"
    (root / ".github").mkdir(parents=True)
    (root / ".github/pull_request_template.md").write_text(TEMPLATE)
    git(root, "init", "--quiet", "--initial-branch", "main")
    git(root, "add", "--all")
    git(root, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "i")
    monkeypatch.chdir(root)
    monkeypatch.setenv("AGENT_GIT_NAME", "Synnax Claude Code[bot]")
    monkeypatch.setenv("AGENT_GIT_EMAIL", "1+bot@users.noreply.github.com")
    monkeypatch.setenv("BLOB_READ_WRITE_TOKEN", "token")
    monkeypatch.delenv("GITHUB_OUTPUT", raising=False)
    return root


# Prints its argument as the result of a Claude Code stream-json run.
RESULT = """printf '{"type": "result", "is_error": false, "result": "%s"}\\n'"""


def fake_agent(tmp_path: Path) -> list[str]:
    fake = write_stubs(tmp_path, {"fake-agent": FAKE_AGENT}) / "fake-agent"
    return ["--prompt", "Fix the thing", "--agent", "claude", "--bin", str(fake)]


def limited_agent(tmp_path: Path, *, status: str, failed: bool, code: int) -> list[str]:
    """A fake Claude Code that reports a rate limit status, then its result."""
    info = {"status": status, "resetsAt": 1795266000, "rateLimitType": "five_hour"}
    events = [
        {"type": "rate_limit_event", "rate_limit_info": info},
        {"type": "result", "is_error": failed, "result": "Stopped."},
    ]
    lines = "\n".join(json.dumps(e) for e in events)
    script = f"#!/bin/sh\ncat << 'EOF'\n{lines}\nEOF\nexit {code}\n"
    fake = write_stubs(tmp_path, {"limited-agent": script}) / "limited-agent"
    return ["--prompt", "Fix it", "--agent", "claude", "--bin", str(fake)]


def erring_agent(tmp_path: Path, *, error: str) -> list[str]:
    """A fake Claude Code that fails with an API error, as it does when Claude
    rejects its OAuth token."""
    text = "OAuth token revoked \u00b7 Please run /login"
    content = [{"type": "text", "text": text}]
    events = [
        {
            "type": "assistant",
            "message": {"role": "assistant", "content": content},
            "parent_tool_use_id": None,
            "error": error,
            "session_id": "s",
            "uuid": "u",
        },
        {"type": "result", "subtype": "success", "is_error": True, "result": text},
    ]
    lines = "\n".join(json.dumps(e) for e in events)
    script = f"#!/bin/sh\ncat << 'EOF'\n{lines}\nEOF\nexit 1\n"
    fake = write_stubs(tmp_path, {"erring-agent": script}) / "erring-agent"
    return ["--prompt", "Fix it", "--agent", "claude", "--bin", str(fake)]


def stream_agent(tmp_path: Path, events: list[dict[str, Any]]) -> list[str]:
    """A fake Claude Code that prints events as stream-json, with each character
    outside ASCII as it is, as Claude Code prints it."""
    fake = tmp_path / "stream-agent"
    lines = "\n".join(json.dumps(e, ensure_ascii=False) for e in events)
    fake.write_text(f"#!/bin/sh\ncat << 'EOF'\n{lines}\nEOF\n", encoding="utf-8")
    fake.chmod(0o755)
    return ["--prompt", "Audit", "--agent", "claude", "--bin", str(fake)]


class TestMain:
    """Tests for whole runs against a fake agent."""

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_log_how_a_run_ended_and_quote_none_of_it(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should print counts that tell why a run ended, and keep the final message
        whole when it holds characters that Python also reads as line breaks."""
        message = "secret\x85\u2028report"
        calls = [
            {"type": "tool_use", "id": "t1", "name": "Read", "input": {"p": "secret"}},
            {"type": "tool_use", "id": "t2", "name": "Bash", "input": {"c": "secret"}},
            {"type": "tool_use", "id": "t3", "name": "secret", "input": {}},
        ]
        results = [
            {"type": "tool_result", "tool_use_id": "t1", "content": "secret"},
            {
                "type": "tool_result",
                "tool_use_id": "t2",
                "is_error": True,
                "content": "secret",
            },
            {
                "type": "tool_result",
                "tool_use_id": "t3",
                "is_error": True,
                "content": "No such tool available: secret",
            },
        ]
        text = [{"type": "text", "text": "secret"}]
        events: list[dict[str, Any]] = [
            {"type": "system", "subtype": "init", "tools": ["Bash", "Read", "Write"]},
            {"type": "system", "subtype": "init_milestone", "message": "secret"},
            {"type": "assistant", "message": {"content": calls}},
            {
                "type": "system",
                "subtype": "permission_denied",
                "tool_name": "Read",
                "decision_reason_code": "outside_reads_blocked",
                "message": "secret",
            },
            {
                "type": "system",
                "subtype": "permission_denied",
                "tool_name": "secret",
                "decision_reason_code": "secret",
                "message": "secret",
            },
            {"type": "user", "message": {"content": results}},
            {"type": "assistant", "message": {"content": text}, "error": "unknown"},
            {"type": "assistant", "message": {"content": text}, "error": "secret"},
            {
                "type": "result",
                "subtype": "success",
                "is_error": False,
                "num_turns": 3,
                "duration_ms": 21500,
                "result": message,
            },
        ]
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(tmp_path / "summary"))
        assert main([*stream_agent(tmp_path, events), "--output", "report"]) == 0
        captured = capsys.readouterr()
        assert captured.out == f"{message}\n"
        assert captured.err == (
            "Claude Code ended with success after 3 turns and 21 s. Tools: Bash 1 (1"
            " failed), Read 1, other 1 (1 failed). Denied: Read (outside_reads_blocked)"
            " 1, other (other) 1. API errors: unknown, other. Final message: 14"
            " characters.\n"
        )

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_deliver_when_the_summary_cannot_read_an_event(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should log only the type of the error and deliver the final message, so a
        new event shape in Claude Code's stream never fails the agent."""
        events: list[dict[str, Any]] = [
            {"type": "system", "subtype": "init", "tools": ["Read"]},
            {"type": "assistant", "message": "secret"},
            {
                "type": "result",
                "subtype": "success",
                "is_error": False,
                "result": "report",
            },
        ]
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(tmp_path / "summary"))
        assert main([*stream_agent(tmp_path, events), "--output", "report"]) == 0
        captured = capsys.readouterr()
        assert captured.out == "report\n"
        assert captured.err == "Could not summarize how Claude Code ended: TypeError.\n"

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_write_the_model_cost_and_budget_left_to_the_step_summary(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should log the model, the stop reason, the cost, and the minutes left before
        the deadline, then the report below them in the step summary."""
        events: list[dict[str, Any]] = [
            {
                "type": "system",
                "subtype": "init",
                "tools": ["Read"],
                "model": "claude-opus-5-5",
            },
            {
                "type": "result",
                "subtype": "success",
                "is_error": False,
                "num_turns": 2,
                "duration_ms": 60000,
                "stop_reason": "end_turn",
                "total_cost_usd": 1.234,
                "result": "Done.",
            },
        ]
        summary = tmp_path / "summary"
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(summary))
        monkeypatch.setenv("AGENT_DEADLINE", str(int(time.time()) + 170 * 60 + 30))
        assert main([*stream_agent(tmp_path, events), "--output", "report"]) == 0
        line = (
            "Claude Code (claude-opus-5-5) ended with success (stop reason end_turn)"
            " after 2 turns and 60 s. Tools: none. Denied: none. API errors: none."
            " Cost: $1.23. Final message: 5 characters. Budget left: 170 min."
        )
        assert capsys.readouterr().err == f"{line}\n"
        assert summary.read_text() == f"{line}\n\nDone.\n"

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_sum_the_turns_and_tokens_of_each_result(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should sum the turns, seconds, and tokens of each result event of a run that
        waits for a background task, and take the cost and final message from the
        last."""
        usage = {
            "input_tokens": 10,
            "cache_read_input_tokens": 900_000,
            "cache_creation_input_tokens": 89_990,
            "output_tokens": 5_000,
        }
        events: list[dict[str, Any]] = [
            {"type": "system", "subtype": "init", "tools": ["Bash"]},
            {
                "type": "result",
                "subtype": "success",
                "is_error": False,
                "num_turns": 40,
                "duration_ms": 2_000_000,
                "total_cost_usd": 2.0,
                "usage": usage,
                "result": "waiting",
            },
            {"type": "system", "subtype": "init", "tools": ["Bash"]},
            {
                "type": "result",
                "subtype": "success",
                "is_error": False,
                "num_turns": 1,
                "duration_ms": 3_000,
                "total_cost_usd": 2.24,
                "usage": usage,
                "result": "Done.",
            },
        ]
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(tmp_path / "summary"))
        assert main([*stream_agent(tmp_path, events), "--output", "report"]) == 0
        captured = capsys.readouterr()
        assert captured.out == "Done.\n"
        assert captured.err == (
            "Claude Code ended with success after 41 turns and 2003 s. Tools: none."
            " Denied: none. API errors: none. Cost: $2.24. Tokens: 20 input, 1,800,000"
            " cache read, 179,980 cache write, 10,000 output, cache read 91% of input."
            " Final message: 5 characters.\n"
        )

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_leave_out_token_counts_that_are_not_integers(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should leave out a token count that is not an integer, and all tokens when
        the usage is not an object, instead of failing the summary."""
        result = {"type": "result", "subtype": "success", "is_error": False}
        events: list[dict[str, Any]] = [
            {"type": "system", "subtype": "init", "tools": ["Read"]},
            {**result, "usage": "secret", "result": "waiting"},
            {
                **result,
                "usage": {
                    "input_tokens": 0,
                    "cache_read_input_tokens": "secret",
                    "cache_creation_input_tokens": None,
                    "output_tokens": True,
                },
                "result": "Done.",
            },
        ]
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(tmp_path / "summary"))
        assert main([*stream_agent(tmp_path, events), "--output", "report"]) == 0
        assert capsys.readouterr().err == (
            "Claude Code ended with success after 0 turns and 0 s. Tools: none."
            " Denied: none. API errors: none. Tokens: 0 input, 0 cache read, 0 cache"
            " write, 0 output. Final message: 5 characters.\n"
        )

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_log_how_a_run_ended_at_its_time_limit(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should print the summary of the events before the kill, without the line
        the kill cut, and no budget below zero when the kill comes after the
        deadline."""
        monkeypatch.setenv("AGENT_DEADLINE", str(int(time.time()) - 5))
        events: list[dict[str, Any]] = [
            {"type": "system", "subtype": "init", "tools": ["Read"]},
            {
                "type": "assistant",
                "message": {
                    "content": [{"type": "tool_use", "id": "t1", "name": "Read"}]
                },
            },
        ]
        fake = tmp_path / "slow-agent"
        lines = "\n".join(json.dumps(e) for e in events)
        write_stub(
            fake,
            f"#!/bin/sh\ncat << 'EOF'\n{lines}\nEOF\nprintf '{{\"type\"'\nsleep 30\n",
        )
        opts = Options(
            prompt="p", agent="claude", output="report", timeout_minutes=0.02
        )
        with pytest.raises(subprocess.TimeoutExpired):
            run_cli(opts, [str(fake)], prompt="p", env={"PATH": "/usr/bin:/bin"})
        assert capsys.readouterr().err == (
            "Claude Code ended with no result. Tools: Read 1. Denied: none. API errors:"
            " none. Budget left: 0 min.\n"
        )

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_log_a_run_with_a_string_message_and_an_unknown_tool_result(
        self, repo: Path, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should count a system event that holds its message as a string, and a
        tool result for a call it did not see, instead of failing the run."""
        result = {"type": "tool_result", "tool_use_id": "t9", "is_error": True}
        events: list[dict[str, Any]] = [
            {"type": "system", "subtype": "init", "tools": ["Read"]},
            {"type": "system", "subtype": "status", "message": "secret"},
            {"type": "user", "message": {"content": [result]}},
            {
                "type": "result",
                "subtype": "success",
                "is_error": False,
                "num_turns": 1,
                "duration_ms": 1000,
                "result": "done",
            },
        ]
        assert main([*stream_agent(tmp_path, events), "--output", "report"]) == 0
        assert capsys.readouterr().err == (
            "Claude Code ended with success after 1 turns and 1 s. Tools: none. Denied:"
            " none. API errors: none. Final message: 4 characters.\n"
        )

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_open_nothing_in_a_dry_run(
        self, repo: Path, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        assert main([*fake_agent(tmp_path), "--dry-run"]) == 0
        branch = git(repo, "branch", "--show-current")
        assert branch.startswith("agent/claude/fix-the-thing-")
        author = git(repo, "log", "-1", "--format=%an|%s")
        assert author == "Synnax Claude Code[bot]|SY-1: Fix the thing"
        err = capsys.readouterr().err
        assert "dry run: git push origin" in err
        assert "dry run: gh pr create" in err
        assert "[SY-1](https://linear.app/synnax/issue/SY-1)" in err
        assert "![shot.png](file://" in err
        assert "## Performance\n\nCosts nothing.\n" in err

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_write_the_report_as_a_step_output(
        self, repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        assert main([*fake_agent(tmp_path), "--output", "report"]) == 0
        lines = output.read_text().splitlines()
        assert lines[0].startswith("report<<EOF_")
        assert lines[1:] == ["Done.", lines[0].removeprefix("report<<")]

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    @pytest.mark.parametrize(
        ("resume", "runs"),
        [
            ([], 1),
            (["--resume-minutes", "30"], 4),
            (["--resume-minutes", "30", "--timeout-minutes", "30"], 1),
        ],
    )
    def test_should_resume_a_session_that_ends_early(
        self, repo: Path, tmp_path: Path, resume: list[str], runs: int
    ) -> None:
        calls = tmp_path / "calls"
        fake = write_stub(
            tmp_path / "early-agent",
            f"#!{sys.executable}\n"
            "import json, sys\n"
            f"with open({str(calls)!r}, 'a') as f:\n"
            "    call = {'argv': sys.argv[1:], 'stdin': sys.stdin.read()}\n"
            "    f.write(json.dumps(call) + '\\n')\n"
            "end = {'type': 'result', 'is_error': False, 'result': 'Done.'}\n"
            "print(json.dumps(end))\n",
        )
        args = ["--prompt", "Audit", "--agent", "claude", "--bin", str(fake)]
        assert main([*args, "--output", "report", *resume]) == 0
        found = [json.loads(line) for line in calls.read_text().splitlines()]
        assert len(found) == runs
        argvs = [call["argv"] for call in found]
        # A pkill -f in another job on the host matches the command line.
        assert all("Audit" not in arg for argv in argvs for arg in argv)
        assert found[0]["stdin"].startswith("Audit\n\nHow to deliver:")
        assert "--resume" not in argvs[0]
        if runs == 1:
            return
        session = argvs[0][argvs[0].index("--session-id") + 1]
        for call in found[1:]:
            assert call["argv"][call["argv"].index("--resume") + 1] == session
            assert "minutes are left before this session stops" in call["stdin"]

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_deliver_the_last_report_when_a_resume_fails(
        self, repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        fake = write_stub(
            tmp_path / "flaky-agent",
            f"#!{sys.executable}\n"
            "import json, sys\n"
            "failed = '--resume' in sys.argv\n"
            "end = {'type': 'result', 'is_error': failed, 'result': 'Opened #1.'}\n"
            "print(json.dumps(end))\n"
            "sys.exit(1 if failed else 0)\n",
        )
        args = ["--prompt", "Audit", "--agent", "claude", "--bin", str(fake)]
        assert main([*args, "--output", "report", "--resume-minutes", "30"]) == 0
        lines = output.read_text().splitlines()
        assert lines[1:] == ["Opened #1.", lines[0].removeprefix("report<<")]

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_deliver_the_report_file_over_the_final_message(
        self, repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        fake = write_stub(
            tmp_path / "report-agent",
            "#!/bin/sh\n"
            'printf "Opened #1." > "$AGENT_OUT_DIR/report.md"\n'
            f"{RESULT} 'The log fetch timed out.'\n",
        )
        args = ["--prompt", "Audit", "--agent", "claude", "--bin", str(fake)]
        assert main([*args, "--output", "report"]) == 0
        lines = output.read_text().splitlines()
        assert lines[1:] == ["Opened #1.", lines[0].removeprefix("report<<")]

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_deliver_the_report_file_of_a_failed_run(
        self, repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        fake = write_stub(
            tmp_path / "failing-agent",
            "#!/bin/sh\n"
            'printf "Opened #1." > "$AGENT_OUT_DIR/report.md"\n'
            """printf '{"type": "result", "is_error": true, "result": "x"}\\n'\n"""
            "exit 1\n",
        )
        args = ["--prompt", "Audit", "--agent", "claude", "--bin", str(fake)]
        with pytest.raises(subprocess.CalledProcessError):
            main([*args, "--output", "report"])
        lines = output.read_text().splitlines()
        assert lines[1:] == ["Opened #1.", lines[0].removeprefix("report<<")]

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_open_no_pr_without_a_commit(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        idle = write_stub(
            tmp_path / "idle-agent", f"#!/bin/sh\n{RESULT} 'Nothing to fix.'\n"
        )
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        argv = ["--prompt", "Fix it", "--agent", "claude", "--bin", str(idle)]
        assert main(argv) == 0
        assert "The agent made no changes" in capsys.readouterr().out
        assert not output.exists()
        assert git(repo, "rev-list", "--count", "HEAD") == "1"

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_open_no_pr_for_a_duplicate(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should deliver neither a commit nor an edit that the agent left."""
        fake = write_stub(
            tmp_path / "duplicate-agent",
            "#!/bin/sh\n"
            "echo a > a.txt && git add a.txt && git commit -qm a\n"
            "echo b > b.txt\n"
            'printf 12 > "$AGENT_OUT_DIR/duplicate.txt"\n'
            f"{RESULT} 'Stopped.'\n",
        )
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        argv = ["--prompt", "Fix it", "--agent", "claude", "--bin", str(fake)]
        assert main(argv) == 0
        assert "already makes this change: 12" in capsys.readouterr().out
        assert not output.exists()
        assert git(repo, "status", "--porcelain") == "?? b.txt"

    def test_should_let_a_report_agent_push(self, tmp_path: Path) -> None:
        text = instructions(
            Options(prompt="p", agent="claude", output="report"), out=tmp_path
        )
        assert "Never push" not in text
        dry = instructions(
            Options(prompt="p", agent="claude", output="report", dry_run=True),
            out=tmp_path,
        )
        assert "never push" in dry

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_exit_limited_with_the_reset_time_at_a_usage_limit(
        self, repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        argv = limited_agent(tmp_path, status="rejected", failed=True, code=1)
        assert main(argv) == LIMITED
        lines = output.read_text().splitlines()
        assert lines[0].startswith("limited-until<<EOF_")
        assert lines[1] == "1795266000"

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_fail_on_an_error_that_no_limit_caused(
        self, repo: Path, tmp_path: Path
    ) -> None:
        argv = limited_agent(tmp_path, status="allowed", failed=True, code=1)
        with pytest.raises(subprocess.CalledProcessError):
            main(argv)

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_exit_rejected_with_the_time_when_claude_rejects_the_token(
        self, repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        before = int(time.time())
        assert main(erring_agent(tmp_path, error="authentication_failed")) == REJECTED
        lines = output.read_text().splitlines()
        assert lines[0].startswith("login-broken<<EOF_")
        assert before <= int(lines[1]) <= int(time.time())

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_fail_on_an_api_error_that_is_not_a_rejected_token(
        self, repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        with pytest.raises(subprocess.CalledProcessError):
            main(erring_agent(tmp_path, error="server_error"))
        assert not output.exists()

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_deliver_a_run_that_a_limit_did_not_stop(
        self, repo: Path, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        argv = limited_agent(tmp_path, status="rejected", failed=False, code=0)
        assert main([*argv, "--output", "report"]) == 0
        assert capsys.readouterr().out == "Stopped.\n"

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_push_the_work_and_show_hosted_images_in_the_pr(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        blob: FakeBlob,
    ) -> None:
        origin = tmp_path / "origin.git"
        git(tmp_path, "init", "--quiet", "--bare", str(origin))
        git(repo, "remote", "add", "origin", str(origin))
        gh = FakeGH(tmp_path)
        gh.serve("pr create", "https://github.com/synnaxlabs/synnax/pull/1")
        monkeypatch.setenv("PATH", f"{gh.bin_dir}:{os.environ['PATH']}")
        monkeypatch.setenv("VERCEL_BLOB_API_URL", blob.url)
        assert main(fake_agent(tmp_path)) == 0
        head = git(repo, "branch", "--show-current")
        assert git(origin, "log", "-1", "--format=%s", head) == "SY-1: Fix the thing"
        [put] = blob.puts
        assert put.body == b"png"
        call = gh.calls()[-1]
        body = Path(call[call.index("--body-file") + 1]).read_text()
        assert f"![shot.png]({FakeBlob.PUBLIC}/{put.pathname})" in body

    @pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
    def test_should_push_the_work_before_a_failed_upload(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        blob: FakeBlob,
    ) -> None:
        origin = tmp_path / "origin.git"
        git(tmp_path, "init", "--quiet", "--bare", str(origin))
        git(repo, "remote", "add", "origin", str(origin))
        monkeypatch.setenv("VERCEL_BLOB_API_URL", blob.url)
        blob.failures = [401]
        with pytest.raises(urllib.error.HTTPError):
            main(fake_agent(tmp_path))
        head = git(repo, "branch", "--show-current")
        assert git(origin, "log", "-1", "--format=%s", head) == "SY-1: Fix the thing"

    def test_should_reject_a_dirty_checkout(self, repo: Path, tmp_path: Path) -> None:
        (repo / "stray.txt").write_text("not the agent's")
        with pytest.raises(SystemExit, match="uncommitted changes"):
            main(fake_agent(tmp_path))

    def test_should_reject_a_missing_blob_token(
        self, repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.delenv("BLOB_READ_WRITE_TOKEN")
        with pytest.raises(SystemExit, match="BLOB_READ_WRITE_TOKEN"):
            main(fake_agent(tmp_path))

    def test_should_reject_a_missing_bot_identity(
        self, repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setenv("GIT_AUTHOR_NAME", "A Person")
        monkeypatch.delenv("AGENT_GIT_EMAIL")
        with pytest.raises(SystemExit, match="bot identity"):
            main(fake_agent(tmp_path))


PRIVATE_AGENT = """#!/bin/sh
echo "secret on stderr" >&2
printf '{"type": "result", "is_error": false, "result": "%s"}\\n' \
    "secret report token=$GH_TOKEN blob=$BLOB_READ_WRITE_TOKEN \
summary=$GITHUB_STEP_SUMMARY \
login=$(cat "$CLAUDE_SECURESTORAGE_CONFIG_DIR/.credentials.json")"
echo "$CLAUDE_CONFIG_DIR" > "$STATE_FILE"
echo refreshed > "$CLAUDE_SECURESTORAGE_CONFIG_DIR/new"
mv "$CLAUDE_SECURESTORAGE_CONFIG_DIR/new" \
    "$CLAUDE_SECURESTORAGE_CONFIG_DIR/.credentials.json"
"""


PRIVATE_FILE_AGENT = """#!/bin/sh
echo "No findings." > "$AGENT_OUT_DIR/report.md"
printf '{"type": "result", "is_error": false, "result": "%s"}\\n' \\
    "The report is in my previous message."
"""


PRIVATE_FAILED_AGENT = """#!/bin/sh
echo "### High: Partial" > "$AGENT_OUT_DIR/report.md"
exit 1
"""


@pytest.fixture
def gpg_key(tmp_path: Path) -> Iterator[tuple[list[str], Path]]:
    """The gpg command of a home with one key pair, and its public key file."""
    # A short home, since the gpg-agent socket path has a length limit.
    home = Path(tempfile.mkdtemp(dir="/tmp"))
    gpg = ["gpg", "--homedir", str(home), "--batch", "--passphrase", ""]
    uid = "Report <report@example.com>"
    generate = [*gpg, "--quick-gen-key", uid, "default", "default", "never"]
    subprocess.run(generate, check=True, capture_output=True)
    key = tmp_path / "key.asc"
    key.write_text(subprocess.check_output([*gpg, "--armor", "--export"], text=True))
    yield gpg, key
    subprocess.run(["gpgconf", "--homedir", str(home), "--kill", "all"])
    shutil.rmtree(home, ignore_errors=True)


@pytest.mark.skipif(shutil.which("gpg") is None, reason="needs gpg")
@pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
class TestTranscript:
    """Tests for the encrypted transcript of a session."""

    def test_should_write_the_output_of_each_run(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        gpg_key: tuple[list[str], Path],
    ) -> None:
        gpg, key = gpg_key
        monkeypatch.setenv("GITHUB_OUTPUT", str(tmp_path / "github_output"))
        fake = write_stub(tmp_path / "agent", f"#!/bin/sh\n{RESULT} 'Run done.'\n")
        transcript = tmp_path / "transcript.asc"
        args = ["--prompt", "Audit", "--agent", "claude", "--bin", str(fake)]
        args += ["--output", "report", "--resume-minutes", "30"]
        args += ["--transcript", str(transcript), "--transcript-key", str(key)]
        assert main(args) == 0
        armor = transcript.read_text()
        assert armor.startswith("-----BEGIN PGP MESSAGE-----")
        plain = subprocess.run(
            [*gpg, "--decrypt"], input=armor, capture_output=True, text=True
        ).stdout
        events = [json.loads(line) for line in plain.splitlines()]
        assert [e["result"] for e in events] == ["Run done."] * (1 + MAX_RESUMES)

    def test_should_write_the_output_of_a_failed_run(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        gpg_key: tuple[list[str], Path],
    ) -> None:
        gpg, key = gpg_key
        monkeypatch.setenv("GITHUB_OUTPUT", str(tmp_path / "github_output"))
        fake = write_stub(tmp_path / "agent", f"#!/bin/sh\n{RESULT} 'Lost.'\nexit 1\n")
        transcript = tmp_path / "transcript.asc"
        args = ["--prompt", "Audit", "--agent", "claude", "--bin", str(fake)]
        args += ["--output", "report"]
        args += ["--transcript", str(transcript), "--transcript-key", str(key)]
        with pytest.raises(subprocess.CalledProcessError):
            main(args)
        plain = subprocess.run(
            [*gpg, "--decrypt"],
            input=transcript.read_text(),
            capture_output=True,
            text=True,
        ).stdout
        assert json.loads(plain)["result"] == "Lost."

    def test_should_keep_the_output_of_a_run_that_times_out(
        self, tmp_path: Path
    ) -> None:
        fake = tmp_path / "slow-agent"
        event = json.dumps({"type": "system", "subtype": "init"})
        write_stub(fake, f"#!/bin/sh\necho '{event}'\nsleep 30\n")
        opts = Options(
            prompt="p", agent="claude", output="report", timeout_minutes=0.02
        )
        streams: list[str] = []
        with pytest.raises(subprocess.TimeoutExpired):
            run_cli(
                opts,
                [str(fake)],
                prompt="p",
                env={"PATH": "/usr/bin:/bin"},
                streams=streams,
            )
        assert streams == [event + "\n"]

    def test_should_stop_before_the_agent_with_a_bad_key(
        self, repo: Path, tmp_path: Path
    ) -> None:
        started = tmp_path / "started"
        fake = write_stub(
            tmp_path / "agent", f"#!/bin/sh\ntouch {started}\n{RESULT} 'Done.'\n"
        )
        key = tmp_path / "key.asc"
        key.write_text("not a key\n")
        args = ["--prompt", "Audit", "--agent", "claude", "--bin", str(fake)]
        args += ["--output", "report"]
        args += ["--transcript", str(tmp_path / "t.asc"), "--transcript-key", str(key)]
        with pytest.raises(SystemExit, match="cannot encrypt"):
            main(args)
        assert not started.exists()

    def test_should_deliver_the_report_when_the_transcript_fails(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capfd: pytest.CaptureFixture[str],
        gpg_key: tuple[list[str], Path],
    ) -> None:
        _, key = gpg_key
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        fake = write_stub(
            tmp_path / "agent", f"#!/bin/sh\nrm {key}\n{RESULT} 'Done.'\n"
        )
        transcript = tmp_path / "transcript.asc"
        args = ["--prompt", "Audit", "--agent", "claude", "--bin", str(fake)]
        args += ["--output", "report"]
        args += ["--transcript", str(transcript), "--transcript-key", str(key)]
        assert main(args) == 0
        lines = output.read_text().splitlines()
        assert lines[1:] == ["Done.", lines[0].removeprefix("report<<")]
        assert "The transcript was not written" in capfd.readouterr().err
        assert not transcript.exists()


@pytest.mark.skipif(shutil.which("gpg") is None, reason="needs gpg")
@pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
class TestPrivateReport:
    """Tests for a report encrypted to a recipient."""

    def test_should_write_only_the_encrypted_report(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capfd: pytest.CaptureFixture[str],
        gpg_key: tuple[list[str], Path],
    ) -> None:
        gpg, key = gpg_key
        agent = write_stub(tmp_path / "private-agent", PRIVATE_AGENT)
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        monkeypatch.setenv("STATE_FILE", str(tmp_path / "state"))
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(tmp_path / "summary"))
        runner_temp = tmp_path / "runner"
        runner_temp.mkdir()
        monkeypatch.setenv("RUNNER_TEMP", str(runner_temp))
        login = tmp_path / "claude"
        login.mkdir()
        (login / ".credentials.json").write_text("seat")
        monkeypatch.setenv("CLAUDE_CONFIG_DIR", str(login))
        capfd.readouterr()
        argv = ["--prompt", "Audit", "--agent", "claude", "--bin", str(agent)]
        assert main([*argv, "--output", "report", "--recipient", str(key)]) == 0
        captured = capfd.readouterr()
        assert "secret" not in captured.out + captured.err
        armor = output.read_text().split("\n", 1)[1].rsplit("\nEOF_", 1)[0]
        assert armor.startswith("-----BEGIN PGP MESSAGE-----")
        plain = subprocess.run(
            [*gpg, "--decrypt"], input=armor, capture_output=True, text=True
        ).stdout
        assert plain == "secret report token= blob= summary= login=seat"
        state = Path((tmp_path / "state").read_text().strip())
        assert state.is_relative_to(runner_temp)
        assert not state.exists()
        summary = (tmp_path / "summary").read_text()
        assert summary.startswith("Claude Code ended with no subtype after 0 turns")
        assert "secret" not in summary
        assert (login / ".credentials.json").read_text() == "refreshed\n"

    def test_should_prefer_the_report_file_to_the_final_message(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        gpg_key: tuple[list[str], Path],
    ) -> None:
        gpg, key = gpg_key
        agent = write_stub(tmp_path / "private-agent", PRIVATE_FILE_AGENT)
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(tmp_path / "summary"))
        runner_temp = tmp_path / "runner"
        runner_temp.mkdir()
        monkeypatch.setenv("RUNNER_TEMP", str(runner_temp))
        login = tmp_path / "claude"
        login.mkdir()
        monkeypatch.setenv("CLAUDE_CONFIG_DIR", str(login))
        argv = ["--prompt", "Audit", "--agent", "claude", "--bin", str(agent)]
        assert main([*argv, "--output", "report", "--recipient", str(key)]) == 0
        armor = output.read_text().split("\n", 1)[1].rsplit("\nEOF_", 1)[0]
        plain = subprocess.run(
            [*gpg, "--decrypt"], input=armor, capture_output=True, text=True
        ).stdout
        assert plain == "No findings."

    def test_should_deliver_the_report_file_of_a_failed_run(
        self,
        repo: Path,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        gpg_key: tuple[list[str], Path],
    ) -> None:
        gpg, key = gpg_key
        agent = write_stub(tmp_path / "private-agent", PRIVATE_FAILED_AGENT)
        output = tmp_path / "github_output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(tmp_path / "summary"))
        runner_temp = tmp_path / "runner"
        runner_temp.mkdir()
        monkeypatch.setenv("RUNNER_TEMP", str(runner_temp))
        login = tmp_path / "claude"
        login.mkdir()
        monkeypatch.setenv("CLAUDE_CONFIG_DIR", str(login))
        argv = ["--prompt", "Audit", "--agent", "claude", "--bin", str(agent)]
        with pytest.raises(subprocess.CalledProcessError):
            main([*argv, "--output", "report", "--recipient", str(key)])
        armor = output.read_text().split("\n", 1)[1].rsplit("\nEOF_", 1)[0]
        plain = subprocess.run(
            [*gpg, "--decrypt"], input=armor, capture_output=True, text=True
        ).stdout
        assert plain == "### High: Partial"

    def test_should_link_the_codex_login_to_the_seat(self, tmp_path: Path) -> None:
        seat = tmp_path / "seat"
        seat.mkdir()
        (seat / "auth.json").write_text("seat")
        out = tmp_path / "out"
        out.mkdir()
        private = private_env({"CODEX_HOME": str(seat)}, out=out)
        login = Path(private["CODEX_HOME"]) / "auth.json"
        assert login.resolve() == (seat / "auth.json").resolve()

    def test_should_keep_a_claude_login_store_that_the_seat_names(
        self, tmp_path: Path
    ) -> None:
        env = {
            "CLAUDE_CONFIG_DIR": str(tmp_path / "config"),
            "CLAUDE_SECURESTORAGE_CONFIG_DIR": str(tmp_path / "store"),
        }
        out = tmp_path / "out"
        out.mkdir()
        private = private_env(env, out=out)
        assert private["CLAUDE_SECURESTORAGE_CONFIG_DIR"] == str(tmp_path / "store")


class TestDelivery:
    """Tests for image storage, timeouts, and Git authentication."""

    def test_should_store_images_as_public_blobs_by_content(
        self, tmp_path: Path, blob: FakeBlob
    ) -> None:
        before, after = tmp_path / "before.PNG", tmp_path / "after.jpg"
        before.write_bytes(b"before")
        after.write_bytes(b"after")
        urls = upload([before, after], prefix="agent", token="t", api=blob.url)
        digests = [hashlib.sha256(b).hexdigest() for b in (b"before", b"after")]
        names = [f"agent/{digests[0]}.png", f"agent/{digests[1]}.jpg"]
        assert urls == [f"{FakeBlob.PUBLIC}/{name}" for name in names]
        assert [put.pathname for put in blob.puts] == names
        assert [put.body for put in blob.puts] == [b"before", b"after"]
        put = blob.puts[1]
        assert put.headers["authorization"] == "Bearer t"
        assert put.headers["x-api-version"] == "13"
        assert put.headers["x-vercel-blob-access"] == "public"
        assert put.headers["x-content-type"] == "image/jpeg"

    def test_should_fail_when_the_blob_api_rejects_an_upload(
        self, tmp_path: Path, blob: FakeBlob
    ) -> None:
        blob.failures = [403]
        shot = tmp_path / "shot.png"
        shot.write_bytes(b"png")
        with pytest.raises(urllib.error.HTTPError, match="403"):
            upload([shot], prefix="agent", token="t", api=blob.url)
        assert blob.failures == []
        assert blob.puts == []

    def test_should_retry_a_failed_upload_on_a_server_error(
        self, tmp_path: Path, blob: FakeBlob
    ) -> None:
        blob.failures = [503]
        shot = tmp_path / "shot.png"
        shot.write_bytes(b"png")
        [url] = upload([shot], prefix="agent", token="t", api=blob.url, backoff=0)
        assert url.startswith(f"{FakeBlob.PUBLIC}/agent/")
        assert len(blob.puts) == 1

    @pytest.mark.skipif(sys.platform == "win32", reason="uses a POSIX shell")
    def test_should_kill_the_agent_and_its_children_on_timeout(
        self, tmp_path: Path
    ) -> None:
        pid_file = tmp_path / "pid"
        script = f"sleep 60 & echo $! > {pid_file}; wait"
        with pytest.raises(subprocess.TimeoutExpired):
            run_agent(
                ["sh", "-c", script],
                prompt="",
                env={"PATH": "/usr/bin:/bin"},
                seconds=1,
            )
        child = pid_file.read_text().strip()
        # The orphaned child may linger as a zombie until init reaps it.
        for _ in range(50):
            ps = subprocess.run(["ps", "-o", "stat=", "-p", child], capture_output=True)
            if not ps.stdout.strip() or ps.stdout.startswith(b"Z"):
                break
            time.sleep(0.1)
        else:
            pytest.fail(f"process {child} still runs")


class FakeGitHub:
    """A local GitHub API that mints an installation token for the App of one
    installation. Records each request. Answers the next ones with `failures`: a status
    fails a request, and bytes are the body of a 200 reply."""

    def __init__(self) -> None:
        self.requests: list[tuple[str, str, dict[str, str], Any]] = []
        self.failures: list[int | bytes] = []
        self.minted = 0
        self._minted = threading.Condition()
        fake = self

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self) -> None:
                self._answer({"id": 42})

            def do_POST(self) -> None:
                with fake._minted:
                    self._answer({"token": f"ghs_{fake.minted + 1}"})

            def _answer(self, reply: dict[str, Any]) -> None:
                length = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(length)) if length else None
                headers = {k.lower(): v for k, v in self.headers.items()}
                fake.requests.append((self.command, self.path, headers, body))
                failure = fake.failures.pop(0) if fake.failures else 200
                if isinstance(failure, bytes):
                    status, data = 200, failure
                else:
                    status, data = failure, json.dumps(reply).encode()
                if failure == 200 and self.command == "POST":
                    fake.minted += 1
                    fake._minted.notify_all()
                self.send_response(status)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def log_message(self, format: str, *args: Any) -> None:
                pass

        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self._server.server_port}"
        threading.Thread(target=self._server.serve_forever, daemon=True).start()

    def wait_minted(self, count: int) -> None:
        """Waits until the fake has minted count tokens."""
        with self._minted:
            if not self._minted.wait_for(lambda: self.minted >= count, timeout=10):
                pytest.fail(f"minted {self.minted} tokens, not {count}")

    def close(self) -> None:
        self._server.shutdown()
        self._server.server_close()


@pytest.fixture
def github() -> Iterator[FakeGitHub]:
    github = FakeGitHub()
    yield github
    github.close()


@pytest.fixture(scope="module")
def key(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """An RSA private key in PEM, beside its public key as `public.pem`."""
    root = tmp_path_factory.mktemp("key")
    private, public = root / "private.pem", root / "public.pem"
    subprocess.run(
        ["openssl", "genrsa", "-out", str(private), "2048"],
        check=True,
        capture_output=True,
    )
    subprocess.run(
        ["openssl", "rsa", "-in", str(private), "-pubout", "-out", str(public)],
        check=True,
        capture_output=True,
    )
    return private


def b64url_decode(text: str) -> bytes:
    return base64.urlsafe_b64decode(text + "=" * (-len(text) % 4))


@pytest.mark.skipif(sys.platform == "win32", reason="signs through /dev/fd")
class TestAppToken:
    """Tests for minting and refreshing GitHub App installation tokens."""

    def test_should_mint_a_token_for_the_repository_alone(
        self, key: Path, github: FakeGitHub, tmp_path: Path
    ) -> None:
        app = App(
            client_id="Iv1.abc",
            key=key.read_bytes(),
            repo="synnaxlabs/synnax",
            api=github.url,
        )
        assert app.mint() == "ghs_1"
        [(_, installation, _, _), (_, mint, headers, body)] = github.requests
        assert installation == "/repos/synnaxlabs/synnax/installation"
        assert mint == "/app/installations/42/access_tokens"
        assert body == {"repositories": ["synnax"], "permissions": PERMISSIONS}
        jwt = headers["authorization"].removeprefix("Bearer ")
        header, claims, signature = jwt.split(".")
        assert json.loads(b64url_decode(header))["alg"] == "RS256"
        payload = json.loads(b64url_decode(claims))
        assert payload["iss"] == "Iv1.abc"
        assert payload["exp"] - payload["iat"] == 600
        (tmp_path / "data").write_text(f"{header}.{claims}")
        (tmp_path / "sig").write_bytes(b64url_decode(signature))
        verify = [
            "openssl",
            "dgst",
            "-sha256",
            "-verify",
            str(key.parent / "public.pem"),
            "-signature",
            str(tmp_path / "sig"),
            str(tmp_path / "data"),
        ]
        subprocess.run(verify, check=True, capture_output=True)

    def test_should_replace_the_token_and_retry_a_failed_refresh(
        self,
        key: Path,
        github: FakeGitHub,
        tmp_path: Path,
        capfd: pytest.CaptureFixture[str],
    ) -> None:
        app = App(client_id="c", key=key.read_bytes(), repo="o/r", api=github.url)
        token = tmp_path / "token"
        github.failures = [200, 200, 502, b"<html>"]
        stop = keep_token(app, path=token, masked=True, refresh=0.01, retry=0.01)
        github.wait_minted(2)
        stop()
        assert token.read_text() == f"ghs_{github.minted}"
        captured = capfd.readouterr()
        masks = [f"::add-mask::ghs_{n}" for n in range(1, github.minted + 1)]
        assert captured.out.splitlines() == masks
        assert "HTTPError" in captured.err
        assert "JSONDecodeError" in captured.err

    def test_should_fail_when_the_first_mint_fails(
        self, key: Path, github: FakeGitHub, tmp_path: Path
    ) -> None:
        app = App(client_id="c", key=key.read_bytes(), repo="o/r", api=github.url)
        github.failures = [401]
        with pytest.raises(urllib.error.HTTPError, match="401"):
            keep_token(app, path=tmp_path / "token", masked=False)

    def test_should_give_git_the_current_token(self, tmp_path: Path) -> None:
        token = tmp_path / "token"
        env = git_auth(dict(os.environ), token=token)
        env["GIT_TERMINAL_PROMPT"] = "0"
        fill = ["git", "credential", "fill"]
        request = "protocol=https\nhost=github.com\npath=synnaxlabs/synnax.git\n\n"
        for value in ("first", "second"):
            token.write_text(value)
            out = subprocess.run(
                fill, input=request, env=env, capture_output=True, text=True
            ).stdout
            assert "username=x-access-token\n" in out
            assert f"password={value}\n" in out

    def test_should_give_gh_the_current_token(self, tmp_path: Path) -> None:
        real = tmp_path / "real"
        real.mkdir()
        write_stub((real / "gh"), '#!/bin/sh\necho "$GH_TOKEN $*"\n')
        token = tmp_path / "app" / "token"
        token.parent.mkdir()
        env = gh_auth({"PATH": f"{real}:/usr/bin:/bin"}, token=token)
        for value in ("first", "second"):
            token.write_text(value)
            out = subprocess.run(
                ["gh", "pr", "list"], env=env, capture_output=True, text=True
            ).stdout
            assert out == f"{value} pr list\n"

    @pytest.mark.parametrize(("flags", "pushes"), [([], True), (["--dry-run"], False)])
    def test_should_give_a_report_agent_the_minted_token(
        self,
        repo: Path,
        key: Path,
        github: FakeGitHub,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
        flags: list[str],
        pushes: bool,
    ) -> None:
        real = tmp_path / "real"
        real.mkdir()
        write_stub((real / "gh"), '#!/bin/sh\necho "$GH_TOKEN"\n')
        monkeypatch.setenv("PATH", f"{real}:{os.environ['PATH']}")
        monkeypatch.setenv("GITHUB_API_URL", github.url)
        monkeypatch.setenv("RUNNER_TEMP", str(tmp_path))
        monkeypatch.setenv("GIT_CONFIG_GLOBAL", os.devnull)
        monkeypatch.setenv("GIT_CONFIG_NOSYSTEM", "1")
        monkeypatch.setenv("GITHUB_ACTIONS", "true")
        agent = write_stub(
            tmp_path / "gh-agent",
            "#!/bin/sh\n"
            "git=$(printf 'protocol=https\\nhost=github.com\\n\\n' |"
            " GIT_TERMINAL_PROMPT=0 git credential fill 2>/dev/null |"
            " grep password)\n"
            f'{RESULT} "gh=$(gh auth token) git=$git"\n',
        )
        read_end, write_end = os.pipe()
        os.write(write_end, key.read_bytes())
        os.close(write_end)
        argv = ["--prompt", "Audit", "--agent", "claude", "--bin", str(agent)]
        argv += ["--output", "report", "--app", "c", "--app-key-fd", str(read_end)]
        assert main([*argv, *flags]) == 0
        git_auth = "password=ghs_1" if pushes else ""
        out = capsys.readouterr().out
        assert out == f"::add-mask::ghs_1\ngh=ghs_1 git={git_auth}\n"


def change_agent(tmp_path: Path, script: str) -> list[str]:
    """A fake Claude Code that runs the shell script in the checkout, then writes the
    PR files of FAKE_AGENT and picks review/bot."""
    fake = write_stub(
        tmp_path / "change-agent",
        FAKE_AGENT.replace(
            'pathlib.Path("fixed.txt").write_text("fixed")',
            f"import subprocess\nsubprocess.run(['sh', '-ec', {script!r}], check=True)",
        ),
    )
    return ["--prompt", "Fix the thing", "--agent", "claude", "--bin", str(fake)]


MIXED = (
    "echo fixed > fixed.txt; mkdir -p .github/workflows;"
    " echo ci > .github/workflows/ci.yaml"
)


@dataclass
class Remote:
    origin: Path
    gh: FakeGH
    output: Path
    summary: Path

    def branches(self) -> list[str]:
        out = git(
            self.origin, "for-each-ref", "--format=%(refname:short)", "refs/heads"
        )
        return out.splitlines()

    def tree(self, branch: str) -> list[str]:
        return git(self.origin, "ls-tree", "-r", "--name-only", branch).splitlines()


@pytest.fixture
def remote(
    repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, blob: FakeBlob
) -> Remote:
    """A bare origin of repo, a fake gh that opens PR 1, and the files of the step
    outputs and the step summary, for run 77."""
    origin = tmp_path / "origin.git"
    git(tmp_path, "init", "--quiet", "--bare", str(origin))
    git(repo, "remote", "add", "origin", str(origin))
    gh = FakeGH(tmp_path)
    gh.serve("pr create", "https://github.com/synnaxlabs/synnax/pull/1")
    gh.serve("pr comment")
    monkeypatch.setenv("PATH", f"{gh.bin_dir}:{os.environ['PATH']}")
    monkeypatch.setenv("VERCEL_BLOB_API_URL", blob.url)
    output, summary = tmp_path / "github_output", tmp_path / "summary"
    monkeypatch.setenv("GITHUB_OUTPUT", str(output))
    monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(summary))
    monkeypatch.setenv("GITHUB_RUN_ID", "77")
    monkeypatch.setenv("GITHUB_REPOSITORY", "synnaxlabs/synnax")
    return Remote(origin=origin, gh=gh, output=output, summary=summary)


def patch_args(tmp_path: Path, key: Path) -> list[str]:
    return ["--patch", str(tmp_path / "change"), "--patch-key", str(key)]


@pytest.mark.skipif(shutil.which("gpg") is None, reason="needs gpg")
@pytest.mark.skipif(sys.platform == "win32", reason="fake agent is a script")
class TestHeldWorkflows:
    """Tests for a change to a workflow, which no agent pushes."""

    def test_should_ask_no_token_for_workflows(self) -> None:
        assert "workflows" not in PERMISSIONS
        with pytest.raises(SystemExit):
            parse(["--prompt", "x", "--agent", "claude", "--workflows"], env={})

    def test_should_push_only_the_files_outside_workflows(
        self,
        repo: Path,
        tmp_path: Path,
        remote: Remote,
        gpg_key: tuple[list[str], Path],
    ) -> None:
        argv = [*change_agent(tmp_path, MIXED), *patch_args(tmp_path, gpg_key[1])]
        assert main(argv) == 0
        [branch] = remote.branches()
        assert "fixed.txt" in remote.tree(branch)
        assert ".github/workflows/ci.yaml" not in remote.tree(branch)
        assert git(remote.origin, "rev-list", "--count", branch) == "2"
        create, comment = remote.gh.calls()[-2:]
        assert create[:3] == ["pr", "create", "--base"]
        labels = [create[i + 1] for i, arg in enumerate(create) if arg == "--label"]
        assert labels == [HUMAN]
        assert comment[:3] == [
            "pr",
            "comment",
            "https://github.com/synnaxlabs/synnax/pull/1",
        ]
        note = Path(comment[comment.index("--body-file") + 1]).read_text()
        assert "`.github/workflows/ci.yaml`" in note
        assert f"{APPLY} 77" in note
        assert note.strip() in remote.summary.read_text()
        assert "held<<" in remote.output.read_text()

    def test_should_push_nothing_for_a_change_to_workflows_alone(
        self,
        repo: Path,
        tmp_path: Path,
        remote: Remote,
        gpg_key: tuple[list[str], Path],
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        script = "mkdir -p .github/workflows; echo ci > .github/workflows/ci.yaml"
        argv = [*change_agent(tmp_path, script), *patch_args(tmp_path, gpg_key[1])]
        assert main(argv) == 0
        assert remote.branches() == []
        assert remote.gh.calls() == []
        assert f"{APPLY} 77" in capsys.readouterr().out
        assert (tmp_path / "change" / "change.patch.asc").is_file()

    def test_should_save_the_whole_change_encrypted(
        self,
        repo: Path,
        tmp_path: Path,
        remote: Remote,
        gpg_key: tuple[list[str], Path],
    ) -> None:
        gpg, key = gpg_key
        argv = [*change_agent(tmp_path, MIXED), *patch_args(tmp_path, key)]
        assert main(argv) == 0
        armor = (tmp_path / "change" / "change.patch.asc").read_text()
        assert armor.startswith("-----BEGIN PGP MESSAGE-----")
        assert "workflows" not in armor
        plain = subprocess.run(
            [*gpg, "--decrypt"], input=armor, capture_output=True, text=True
        ).stdout
        assert "+++ b/fixed.txt" in plain
        assert "+++ b/.github/workflows/ci.yaml" in plain
        info = json.loads((tmp_path / "change" / "change.json").read_text())
        assert info["held"] == [".github/workflows/ci.yaml"]
        assert info["branch"] == remote.branches()[0]
        assert info["pr"] is None

    def test_should_push_the_rest_when_gpg_refuses_the_key(
        self,
        repo: Path,
        tmp_path: Path,
        remote: Remote,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        key = tmp_path / "key.asc"
        key.write_text("not a key\n")
        argv = [*change_agent(tmp_path, MIXED), *patch_args(tmp_path, key)]
        assert main(argv) == 0
        error = capsys.readouterr().err
        assert "The change was not saved" in error
        assert "gpg failed" in error
        assert not (tmp_path / "change" / "change.patch.asc").exists()
        [branch] = remote.branches()
        assert "fixed.txt" in remote.tree(branch)
        assert ".github/workflows/ci.yaml" not in remote.tree(branch)
        assert "could not save the change" in remote.summary.read_text()

    def test_should_keep_the_change_when_the_push_is_refused(
        self,
        repo: Path,
        tmp_path: Path,
        remote: Remote,
        gpg_key: tuple[list[str], Path],
    ) -> None:
        write_stub(
            remote.origin / "hooks" / "pre-receive",
            "#!/bin/sh\necho refused >&2\nexit 1\n",
        )
        argv = [*fake_agent(tmp_path), *patch_args(tmp_path, gpg_key[1])]
        with pytest.raises(subprocess.CalledProcessError):
            main(argv)
        assert remote.branches() == []
        assert (tmp_path / "change" / "change.patch.asc").is_file()

    @pytest.mark.parametrize(
        ("setup", "script", "tier"),
        [
            (
                "",
                "mkdir -p .github/actions/a; echo x > .github/actions/a/action.yaml",
                HUMAN,
            ),
            ("", "mkdir -p .github/scripts; echo x > .github/scripts/gh.py", HUMAN),
            ("", "mkdir -p .github/agents; echo x > .github/agents/setup.sh", HUMAN),
            ("", "mkdir -p infra/agent-cli; echo x > infra/agent-cli/a.json", HUMAN),
            ("", "mkdir -p scripts/agent; echo x > scripts/agent/agent.py", HUMAN),
            ("", "mkdir -p .github/scripts; echo x > '.github/scripts/café.py'", HUMAN),
            (".github/scripts/gh.py", "git mv .github/scripts/gh.py gh.py", HUMAN),
            ("", "echo x > .github/dependabot.yml", "review/bot"),
            ("", "echo x > fixed.txt", "review/bot"),
        ],
    )
    def test_should_ask_a_person_to_review_a_change_to_ci(
        self,
        repo: Path,
        tmp_path: Path,
        remote: Remote,
        setup: str,
        script: str,
        tier: str,
    ) -> None:
        if setup:
            (repo / setup).parent.mkdir(parents=True, exist_ok=True)
            (repo / setup).write_text("a file with enough lines to be a rename\n" * 5)
            git(repo, "add", "--all")
            git(repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "s")
        argv = [*change_agent(tmp_path, script), "--labels", "bug,review/bot"]
        assert main(argv) == 0
        create = remote.gh.calls()[-1]
        labels = [create[i + 1] for i, arg in enumerate(create) if arg == "--label"]
        assert labels == ["bug", tier]
        body = Path(create[create.index("--body-file") + 1]).read_text()
        assert f"## Review tier\n\n`{tier}`\n" in body

    def test_should_comment_on_the_pr_when_it_holds_back_every_file(
        self,
        repo: Path,
        tmp_path: Path,
        remote: Remote,
        gpg_key: tuple[list[str], Path],
    ) -> None:
        git(repo, "push", "--quiet", "origin", "HEAD:refs/heads/pr-branch")
        before = git(remote.origin, "rev-parse", "pr-branch")
        remote.gh.serve(
            "pr view", {"headRefName": "pr-branch", "isCrossRepository": False}
        )
        remote.gh.serve("pr checkout")
        script = "mkdir -p .github/workflows; echo ci > .github/workflows/ci.yaml"
        argv = [*change_agent(tmp_path, script), *patch_args(tmp_path, gpg_key[1])]
        assert main([*argv, "--pr", "3"]) == 0
        assert git(remote.origin, "rev-parse", "pr-branch") == before
        comment = remote.gh.calls()[-1]
        assert comment[:3] == ["pr", "comment", "3"]
        body = Path(comment[comment.index("--body-file") + 1]).read_text()
        assert "`.github/workflows/ci.yaml`" in body
        assert f"{APPLY} 77" in body
        info = json.loads((tmp_path / "change" / "change.json").read_text())
        assert (info["branch"], info["pr"]) == ("pr-branch", 3)

    def test_should_say_the_change_is_lost_when_it_was_not_saved(
        self, repo: Path, tmp_path: Path, remote: Remote
    ) -> None:
        assert main(change_agent(tmp_path, MIXED)) == 0
        comment = remote.gh.calls()[-1]
        note = Path(comment[comment.index("--body-file") + 1]).read_text()
        assert "could not save the change, so it is lost" in note
        assert APPLY not in note

    def test_should_name_the_artifact_in_the_command(self) -> None:
        note = held_note(["a"], run_id="77", check_run_id="5", saved=True)
        assert f"{APPLY} 77 5\n" in note
        assert f"{APPLY} 77\n" in held_note(
            ["a"], run_id="77", check_run_id=None, saved=True
        )
