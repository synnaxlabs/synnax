#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import subprocess
import sys
from pathlib import Path
from typing import Any

import pytest
import yaml
from scripts_common import FakeGH

import agent_progress
from failed_jobs import RERUN, STOPS

GITHUB = Path(__file__).resolve().parents[2]
RUN = "https://github.com/synnaxlabs/synnax/actions/runs/7"
LIMIT, LOGIN = STOPS
STOPPED = f"Stopped at a usage limit: Agent. {RERUN}"
QA = ("agent.console-qa.yaml", "slack", "Post the issue link")
LINT = ("agent.lint.yaml", "report", "Post the report to Slack")
TRIAGE = ("nightly.yaml", "triage-report", "Post the triage to Slack")
HITL = ("test.hitl.yaml", "notify", "Post the failure to Slack")


def job(name: str, conclusion: str | None = "failure", *passed: str) -> dict[str, Any]:
    steps = [{"name": s, "conclusion": "success"} for s in passed]
    return {
        "id": name,
        "name": name,
        "conclusion": conclusion,
        "runner_id": 1,
        "steps": steps,
    }


class Harness:
    """Runs the script, or the post step of a workflow, with a fake `gh` and `curl`."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.gh.serve("issue list", [])
        curl = self.gh.bin_dir / "curl"
        curl.write_text("#!/usr/bin/env bash\njq -r .text\n")
        curl.chmod(0o755)
        self.env = {
            **os.environ,
            "PATH": f"{self.gh.bin_dir}:{os.environ['PATH']}",
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
            "GITHUB_SERVER_URL": "https://github.com",
            "GITHUB_RUN_ID": "7",
            "RUN_URL": RUN,
        }

    def annotate(self, name: str, message: str) -> None:
        self.gh.serve(f"api */check-runs/{name}/annotations", [{"message": message}])

    def run(self, *command: str, **env: str) -> str:
        out = subprocess.check_output(
            command, cwd=GITHUB.parent, env={**self.env, **env}, text=True
        )
        return out.strip()

    def line(self, *jobs: dict[str, Any]) -> str:
        self.gh.serve("api */runs/7/jobs*", {"jobs": list(jobs)})
        return self.run(sys.executable, ".github/scripts/failed_jobs.py", "7")

    def post(
        self, step: tuple[str, str, str], *jobs: dict[str, Any], **env: str
    ) -> str:
        workflow, name, title = step
        self.gh.serve("api */runs/7/jobs*", *([{"jobs": list(jobs)}] if jobs else []))
        text = (GITHUB / "workflows" / workflow).read_text()
        steps = yaml.safe_load(text)["jobs"][name]["steps"]
        [script] = [s["run"] for s in steps if s.get("name") == title]
        return self.run("bash", "-e", "-c", script, **env)


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestLine:
    """Tests for the line that the script prints."""

    @pytest.mark.parametrize(
        ("jobs", "line"),
        [
            ([job("a"), job("b", "success"), job("c", None)], "Failed job: a."),
            ([job(n) for n in "abc"], "Failed jobs: a, b, c."),
            ([job(n) for n in "abcde"], "Failed jobs: a, b, c, and 2 more."),
            ([job("CI / OK"), job("CI / Core")], "Failed job: CI / Core."),
            ([job("CI / OK")], "Failed job: CI / OK."),
            ([job("a", "success")], ""),
            ([job("Agent", "failure", LIMIT), job("b")], STOPPED),
            (
                [job("a", "failure", LOGIN)],
                f"Stopped when Claude rejected the login: a. {RERUN}",
            ),
        ],
    )
    def test_should_name_the_jobs(
        self, harness: Harness, jobs: list[dict[str, Any]], line: str
    ) -> None:
        assert harness.line(*jobs) == line

    def test_should_name_a_timeout_and_no_other_cancelled_job(
        self, harness: Harness
    ) -> None:
        """Should tell a job that timed out, which ends cancelled on a runner, from a
        job that a person or the relay cancelled."""
        harness.annotate(
            "slow", "The job has exceeded the maximum execution time of 1h30m0s"
        )
        harness.annotate("stopped", "The operation was canceled.")
        queued = {**job("queued", "cancelled"), "runner_id": None}
        jobs = [job("slow", "cancelled"), job("stopped", "cancelled"), queued]
        assert harness.line(job("CI / OK"), *jobs) == "Failed job: slow."

    def test_should_name_the_steps_of_the_agent_workflow(self) -> None:
        agent = yaml.safe_load((GITHUB / "workflows/agent.yaml").read_text())
        steps = {s.get("name") for j in agent["jobs"].values() for s in j["steps"]}
        assert set(STOPS) <= steps
        assert agent_progress.STOPS == STOPS


class TestPosts:
    """Tests for the text that each workflow posts."""

    AGENT = job("Agent", "failure", LIMIT)

    def test_should_keep_the_text_of_a_passed_console_qa_run(
        self, harness: Harness
    ) -> None:
        text = harness.post(QA, RESULT="success")
        assert text == f"Console QA: the run filed no issue. <{RUN}|Run>"

    def test_should_say_that_the_console_qa_run_failed(self, harness: Harness) -> None:
        text = harness.post(QA, job("Agent"), RESULT="failure")
        failed = f"Console QA: the run failed. <{RUN}|Run>"
        assert text == f"{failed}\nFailed job: Agent."
        harness.gh.fail("api */runs/7/jobs*", "HTTP 404")
        assert harness.post(QA, RESULT="failure") == failed

    def test_should_link_the_issue_of_a_failed_console_qa_run(
        self, harness: Harness
    ) -> None:
        issue = {"title": "QA", "url": "https://issue", "body": RUN}
        harness.gh.serve("issue list", [issue])
        assert harness.post(QA, self.AGENT, RESULT="failure") == (
            f"Console QA: the run failed after it filed <https://issue|QA>. <{RUN}|Run>"
            f"\n{STOPPED}"
        )

    def test_should_say_what_stopped_the_lint_pass(self, harness: Harness) -> None:
        text = harness.post(LINT, self.AGENT, RESULT="failure", REPORT="")
        assert f"The weekly lint pass did not finish (failure). {STOPPED}" in text

    def test_should_say_what_stopped_the_triage(self, harness: Harness) -> None:
        text = harness.post(TRIAGE, self.AGENT, RESULT="failure", PR_URL="")
        assert text == (
            f"*Nightly triage*\nOpened no fix (failure). {STOPPED}\n<{RUN}|Run>"
        )

    def test_should_name_the_failed_job_of_hitl(self, harness: Harness) -> None:
        text = harness.post(HITL, job("Test"), HOLDERS="")
        assert text == f"HITL tests failed: {RUN}\nFailed job: Test."
        harness.gh.fail("api */runs/7/jobs*", "HTTP 404")
        assert harness.post(HITL, HOLDERS="") == f"HITL tests failed: {RUN}"
