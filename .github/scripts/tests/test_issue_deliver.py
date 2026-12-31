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
from pathlib import Path
from typing import Any

import pytest
import yaml

import gh
from flake_agent import DONE
from issue_deliver import deliver

WORKFLOWS = Path(__file__).resolve().parents[2] / "workflows"
REPO = "synnaxlabs/synnax"
BRANCH = "agent/issue-1630-7"
RUN_URL = "https://github.com/synnaxlabs/synnax/actions/runs/7"
BOT = "synnax-claude-code[bot]"


def git(path: Path, *args: str) -> str:
    identity = ("-c", "user.name=a", "-c", "user.email=a@example.com")
    return subprocess.run(
        ["git", "-C", str(path), *identity, *args],
        check=True,
        stdout=subprocess.PIPE,
        text=True,
    ).stdout


class Job:
    """The checkout of the deliver job, a bare origin, the files of the agent, and a gh
    that keeps the pull requests it opens."""

    def __init__(self, path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        self.origin = path / "origin.git"
        self.checkout = path / "checkout"
        self.handoff = path / "handoff"
        self.handoff.mkdir()
        self.pulls: list[dict[str, Any]] = []
        self.labels: list[str] = []
        self.comments: list[str] = []
        self.fail_label = False
        git(path, "init", "-q", "--bare", "-b", "main", str(self.origin))
        git(path, "clone", "-q", str(self.origin), str(self.checkout))
        (self.checkout / "plot.ts").write_text("old\n")
        git(self.checkout, "add", ".")
        git(self.checkout, "commit", "-q", "-m", "start")
        git(self.checkout, "push", "-q", "origin", "HEAD:main")
        monkeypatch.setattr(gh, "api", self.api)
        monkeypatch.chdir(self.checkout)

    def api(self, path: str, *args: str, retry: bool = True) -> str:
        if path == f"users/{BOT}":
            return "42\n"
        if path.startswith(f"repos/{REPO}/pulls?state=all&head=synnaxlabs:"):
            heads = [pull["head"] for pull in self.pulls]
            return "9\thttps://pull\n" if path.split(":")[1] in heads else ""
        if path == f"repos/{REPO}/issues/1630/comments?per_page=100":
            comments = [
                {"body": c, "html_url": "https://comment"} for c in self.comments
            ]
            return subprocess.run(
                ["jq", "-r", args[args.index("--jq") + 1]],
                input=json.dumps(comments),
                check=True,
                stdout=subprocess.PIPE,
                text=True,
            ).stdout
        assert not retry
        body = json.loads(Path(args[args.index("--input") + 1]).read_text())
        if path == f"repos/{REPO}/pulls":
            self.pulls.append(body)
            return "9\thttps://pull\n"
        if path == f"repos/{REPO}/issues/9/labels":
            if self.fail_label:
                raise subprocess.CalledProcessError(1, "gh")
            self.labels += body["labels"]
            return "1\n"
        assert path == f"repos/{REPO}/issues/1630/comments"
        self.comments.append(body["body"])
        return "https://comment\n"

    def change(self, name: str, *, title: str = "[pluto] Draw\nthe plot\n") -> None:
        """Leaves a title and a patch that writes the file name."""
        file = self.checkout / name
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text("new\n")
        git(self.checkout, "add", ".")
        self.pack(title=title)

    def pack(self, *, title: str = "[pluto] Draw\nthe plot\n") -> None:
        """Leaves a title and a patch of the index, as the agent job packs it."""
        (self.handoff / "title.txt").write_text(title)
        patch = git(self.checkout, "diff", "--binary", "--cached")
        (self.handoff / "change.patch").write_text(patch)
        git(self.checkout, "reset", "-q", "--hard")

    def run(self, *, failed: bool = False) -> str:
        return deliver(
            self.handoff,
            repo=REPO,
            issue=1630,
            branch=BRANCH,
            run_url=RUN_URL,
            bot=BOT,
            failed=failed,
            store=lambda paths: [f"https://blob/{p.name}" for p in paths],
        )

    @property
    def branches(self) -> list[str]:
        refs = git(self.origin, "for-each-ref", "--format=%(refname:short)")
        return [ref for ref in refs.split() if ref != "main"]


@pytest.fixture
def job(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Job:
    return Job(tmp_path, monkeypatch)


class TestPullRequest:
    def test_should_push_the_change_as_the_app(self, job: Job) -> None:
        job.change("plot.ts")
        assert job.run() == "https://pull"
        (branch,) = job.branches
        assert branch.startswith(f"{BRANCH}-")
        assert git(job.origin, "show", f"{branch}:plot.ts") == "new\n"
        log = git(job.origin, "log", "-1", "--format=%an %ae %s", branch)
        assert log == f"{BOT} 42+{BOT}@users.noreply.github.com [pluto] Draw the plot\n"
        assert job.pulls[0]["title"] == "[pluto] Draw the plot"
        assert job.pulls[0]["head"] == branch
        assert job.comments == []

    def test_should_set_the_label_itself(self, job: Job) -> None:
        job.change("plot.ts")
        (job.handoff / "labels.txt").write_text("review/bot")
        job.run()
        assert job.labels == ["review/human"]

    def test_should_finish_a_delivery_that_failed_halfway(self, job: Job) -> None:
        job.change("plot.ts")
        job.fail_label = True
        with pytest.raises(subprocess.CalledProcessError):
            job.run()
        git(job.checkout, "reset", "-q", "--hard", "origin/main")
        job.fail_label = False
        assert job.run() == "https://pull"
        assert len(job.branches) == len(job.pulls) == 1
        assert job.labels == ["review/human"]

    @pytest.mark.parametrize(
        ("body", "want"),
        [
            ("Text.\n\nFixes #1630", "Text.\n\nFixes #1630\n\nAn agent"),
            ("Fixes #16301", "Refs #1630\n\nFixes #16301\n\nAn agent"),
        ],
    )
    def test_should_always_name_the_issue(self, job: Job, body: str, want: str) -> None:
        job.change("plot.ts")
        (job.handoff / "body.md").write_text(body)
        job.run()
        assert job.pulls[0]["body"].startswith(want)

    def test_should_show_the_images(self, job: Job) -> None:
        job.change("plot.ts")
        (job.handoff / "images").mkdir()
        (job.handoff / "images" / "after.png").write_bytes(b"x")
        (job.handoff / "images" / "run.sh").write_bytes(b"x")
        job.run()
        assert "![after.png](https://blob/after.png)" in job.pulls[0]["body"]
        assert "run.sh" not in job.pulls[0]["body"]


class TestComment:
    def test_should_post_the_comment_of_the_agent(self, job: Job) -> None:
        (job.handoff / "change.patch").write_text("")
        (job.handoff / "comment.md").write_text("Fixed on main.")
        assert job.run() == "https://comment"
        assert job.comments == [f"{DONE}\nFixed on main.\n\n[Run]({RUN_URL})"]
        assert job.pulls == []

    def test_should_say_once_per_run_that_the_agent_failed(self, job: Job) -> None:
        job.change("plot.ts", title="")
        for _ in range(2):
            assert job.run(failed=True) == "https://comment"
        assert job.comments == [
            f"The agent job failed before it finished: [run]({RUN_URL})."
        ]
        assert job.branches == []

    def test_should_deliver_what_a_failed_agent_finished(self, job: Job) -> None:
        (job.handoff / "comment.md").write_text("Fixed on main.")
        assert job.run(failed=True) == "https://comment"
        (job.handoff / "comment.md").unlink()
        job.change("plot.ts")
        assert job.run(failed=True) == "https://pull"

    def test_should_not_deliver_a_change_with_no_title(self, job: Job) -> None:
        job.change("plot.ts", title="")
        job.run()
        assert "no finished change" in job.comments[0]
        assert job.pulls == []
        assert job.branches == []

    @pytest.mark.parametrize(
        "name",
        [
            ".github/workflows/ci.yaml",
            ".github/agents/setup.sh",
            ".github/scripts/fork_approved.sh",
            ".github/actions/setup-uv/action.yaml",
            ".github/labeler.yml",
            ".github/flakes.json",
            ".github/exports-go/CLAUDE.md",
            ".github/exports-go/x/list.json",
            ".github/exports-go/run.sh",
            ".github/exports-py.json.sh",
            ".GitHub/workflows/ci.yaml",
            ".GitHub/exports-py.json",
            ".Claude/settings.json",
            "x/go/agents.md",
            ".gitmodules",
            ".sedosaur/rules/go.md",
            ".githooks/pre-commit",
            ".claude/settings.json",
            "console/.claude/skills/x/SKILL.md",
            ".agents/skills/x/SKILL.md",
            ".codex/config.toml",
            ".mcp.json",
            "AGENTS.md",
            "x/go/AGENTS.md",
            "pluto/CLAUDE.md",
            "docs/agents/testing.md",
            "infra/agent-cli/package.json",
        ],
    )
    def test_should_open_no_pull_request_for_a_protected_file(
        self, job: Job, name: str
    ) -> None:
        job.change(name)
        job.run()
        assert f"`{name}`" in job.comments[0]
        assert job.pulls == []
        assert job.branches == []

    def test_should_open_no_pull_request_for_a_symlink(self, job: Job) -> None:
        (job.checkout / "notes").symlink_to(".claude")
        git(job.checkout, "add", ".")
        job.pack()
        job.run()
        assert "`notes`" in job.comments[0]
        assert job.pulls == []

    def test_should_open_no_pull_request_for_a_submodule(self, job: Job) -> None:
        commit = git(job.checkout, "rev-parse", "HEAD").strip()
        entry = f"160000,{commit},vendor/lib"
        git(job.checkout, "update-index", "--add", "--cacheinfo", entry)
        job.pack()
        job.run()
        assert "`vendor/lib`" in job.comments[0]
        assert job.pulls == []

    def test_should_open_no_pull_request_for_a_rename_of_a_protected_file(
        self, job: Job
    ) -> None:
        (job.checkout / "AGENTS.md").write_text("rules\n" * 20)
        git(job.checkout, "add", ".")
        git(job.checkout, "commit", "-q", "-m", "rules")
        git(job.checkout, "mv", "AGENTS.md", "notes.md")
        job.pack()
        assert "rename from AGENTS.md" in (job.handoff / "change.patch").read_text()
        job.run()
        assert "`AGENTS.md`" in job.comments[0]
        assert job.pulls == []

    @pytest.mark.parametrize(
        "name",
        [
            ".github/dead-code-py.json",
            ".github/exports-go.json",
            ".github/exports-go/sy-1-plot.json",
            ".github/exports-py.json",
            "docs/tech/rfc/0001-agents.md",
            "scripts/tests/test_fix.py",
        ],
    )
    def test_should_open_a_pull_request_for_a_file_that_steers_no_agent(
        self, job: Job, name: str
    ) -> None:
        job.change(name)
        assert job.run() == "https://pull"


class TestWorkflow:
    def test_should_give_the_agent_no_secret_that_writes_to_github(self) -> None:
        workflow = yaml.safe_load((WORKFLOWS / "agent.issue.yaml").read_text())
        agent = workflow["jobs"]["agent"]
        assert agent["permissions"] == {"contents": "read"}
        assert set(agent["secrets"]) == {"SYNNAX_LICENSE_TOKEN"}
        assert agent["with"]["handoff"] != ""

    def test_should_run_no_other_agent_on_the_seat_of_issue_agents(self) -> None:
        pools = {}
        for path in WORKFLOWS.glob("*.yaml"):
            jobs = yaml.safe_load(path.read_text())["jobs"]
            for name, job in jobs.items():
                on = job.get("with", {}).get("pool") or job.get("runs-on", "")
                if on == "issue" or "issue" in on:
                    pools[path.name, name] = on
        assert pools == {("agent.issue.yaml", "agent"): "issue"}

    def test_should_mint_no_app_token_for_a_handoff(self) -> None:
        workflow = yaml.safe_load((WORKFLOWS / "agent.yaml").read_text())
        steps = {s.get("name"): s for s in workflow["jobs"]["run"]["steps"]}
        assert steps["Mint the GitHub App token"]["if"] == "inputs.handoff == ''"
        assert "inputs.handoff == ''" in steps["Run the agent"]["env"]["APP_KEY"]
