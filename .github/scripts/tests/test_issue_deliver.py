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

import pytest
import yaml

import gh
from flake_agent import DONE
from issue_deliver import deliver

WORKFLOWS = Path(__file__).resolve().parents[2] / "workflows"
REPO = "synnaxlabs/synnax"
BRANCH = "agent/issue-1630-7-1"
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
    that records the pull request it opens."""

    def __init__(self, path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        self.origin = path / "origin.git"
        self.checkout = path / "checkout"
        self.handoff = path / "handoff"
        self.handoff.mkdir()
        self.created = path / "created"
        self.comments: list[str] = []
        git(path, "init", "-q", "--bare", "-b", "main", str(self.origin))
        git(path, "clone", "-q", str(self.origin), str(self.checkout))
        (self.checkout / "plot.ts").write_text("old\n")
        git(self.checkout, "add", ".")
        git(self.checkout, "commit", "-q", "-m", "start")
        git(self.checkout, "push", "-q", "origin", "HEAD:main")
        fake = path / "bin" / "gh"
        fake.parent.mkdir()
        fake.write_text(
            f'#!/bin/sh\nprintf "%s\\n" "$@" > {self.created}\n'
            f"cat > {self.created}.body\necho https://pull\n"
        )
        fake.chmod(0o755)
        monkeypatch.setenv("PATH", f"{fake.parent}{os.pathsep}{os.environ['PATH']}")
        monkeypatch.setattr(gh, "api", self.api)
        monkeypatch.chdir(self.checkout)

    def api(self, path: str, *args: str, retry: bool = True) -> str:
        if path == f"users/{BOT}":
            return "42\n"
        assert path == f"repos/{REPO}/issues/1630/comments"
        assert not retry
        body = json.loads(Path(args[args.index("--input") + 1]).read_text())
        self.comments.append(body["body"])
        return "https://comment\n"

    def change(self, name: str) -> None:
        """Leaves a patch that writes the file name, as the agent job packs it."""
        file = self.checkout / name
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text("new\n")
        git(self.checkout, "add", ".")
        patch = git(self.checkout, "diff", "--binary", "--cached")
        (self.handoff / "change.patch").write_text(patch)
        git(self.checkout, "reset", "-q", "--hard")

    def run(self) -> str:
        return deliver(
            self.handoff,
            repo=REPO,
            issue=1630,
            branch=BRANCH,
            run_url=RUN_URL,
            bot=BOT,
            store=lambda paths: [f"https://blob/{p.name}" for p in paths],
        )

    @property
    def body(self) -> str:
        return Path(f"{self.created}.body").read_text()


@pytest.fixture
def job(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Job:
    return Job(tmp_path, monkeypatch)


class TestPullRequest:
    def test_should_push_the_change_as_the_app(self, job: Job) -> None:
        job.change("plot.ts")
        (job.handoff / "title.txt").write_text("[pluto] Draw\nthe plot\n")
        assert job.run() == "https://pull"
        assert git(job.origin, "show", f"{BRANCH}:plot.ts") == "new\n"
        log = git(job.origin, "log", "-1", "--format=%an %ae %s", BRANCH)
        assert log == f"{BOT} 42+{BOT}@users.noreply.github.com [pluto] Draw the plot\n"
        assert job.comments == []

    def test_should_set_the_label_and_branch_itself(self, job: Job) -> None:
        job.change("plot.ts")
        (job.handoff / "labels.txt").write_text("review/bot")
        job.run()
        args = job.created.read_text().splitlines()
        assert args[args.index("--label") + 1] == "review/human"
        assert args.count("--label") == 1
        assert args[args.index("--head") + 1] == BRANCH
        assert args[args.index("--title") + 1] == "[agent] Work on issue #1630"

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
        assert job.body.startswith(want)

    def test_should_show_the_images(self, job: Job) -> None:
        job.change("plot.ts")
        (job.handoff / "images").mkdir()
        (job.handoff / "images" / "after.png").write_bytes(b"x")
        (job.handoff / "images" / "run.sh").write_bytes(b"x")
        job.run()
        assert "![after.png](https://blob/after.png)" in job.body
        assert "run.sh" not in job.body


class TestComment:
    def test_should_post_the_comment_of_the_agent(self, job: Job) -> None:
        (job.handoff / "change.patch").write_text("")
        (job.handoff / "comment.md").write_text("Fixed on main.")
        assert job.run() == "https://comment"
        assert job.comments == [f"{DONE}\nFixed on main.\n\n[Run]({RUN_URL})"]
        assert not job.created.exists()

    def test_should_say_that_the_agent_left_nothing(self, job: Job) -> None:
        job.run()
        assert "left no comment" in job.comments[0]

    @pytest.mark.parametrize(
        "name", [".github/workflows/ci.yaml", ".github/agents/setup.sh"]
    )
    def test_should_open_no_pull_request_for_a_protected_file(
        self, job: Job, name: str
    ) -> None:
        job.change(name)
        job.run()
        assert f"`{name}`" in job.comments[0]
        assert not job.created.exists()
        assert BRANCH not in git(job.origin, "branch", "--list")


class TestWorkflow:
    def test_should_give_the_agent_no_secret_that_writes_to_github(self) -> None:
        workflow = yaml.safe_load((WORKFLOWS / "agent.issue.yaml").read_text())
        agent = workflow["jobs"]["agent"]
        assert agent["permissions"] == {"contents": "read"}
        assert set(agent["secrets"]) == {"SYNNAX_LICENSE_TOKEN"}
        assert agent["with"]["handoff"] != ""

    def test_should_mint_no_app_token_for_a_handoff(self) -> None:
        workflow = yaml.safe_load((WORKFLOWS / "agent.yaml").read_text())
        steps = {s.get("name"): s for s in workflow["jobs"]["run"]["steps"]}
        assert steps["Mint the GitHub App token"]["if"] == "inputs.handoff == ''"
        assert "inputs.handoff == ''" in steps["Run the agent"]["env"]["APP_KEY"]
