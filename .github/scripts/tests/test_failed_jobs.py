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
from failed_jobs import RERUN, STOPS, line, stopped

GITHUB = Path(__file__).resolve().parents[2]
SCRIPT = GITHUB / "scripts" / "failed_jobs.py"
LIMIT, LOGIN = STOPS
RUN = "https://github.com/synnaxlabs/synnax/actions/runs/7"


def job(name: str, conclusion: str | None = "failure", *passed: str) -> dict[str, Any]:
    steps = [{"name": s, "conclusion": "success"} for s in passed]
    return {"name": name, "conclusion": conclusion, "steps": steps}


class TestLine:
    """Tests for the line that names the failed jobs."""

    def test_should_name_one_job(self) -> None:
        assert line([job("CI / Core"), job("CI / X", "success")]) == (
            "Failed job: CI / Core."
        )

    def test_should_name_three_jobs_and_count_the_rest(self) -> None:
        assert line([job(n) for n in "abc"]) == "Failed jobs: a, b, c."
        assert line([job(n) for n in "abcde"]) == "Failed jobs: a, b, c, and 2 more."

    def test_should_leave_out_a_job_that_fails_for_another_job(self) -> None:
        assert line([job("CI / OK"), job("CI / Core", "timed_out")]) == (
            "Failed job: CI / Core."
        )

    def test_should_name_an_aggregate_job_that_failed_alone(self) -> None:
        assert line([job("CI / OK")]) == "Failed job: CI / OK."

    def test_should_say_nothing_with_no_failed_job(self) -> None:
        assert line([job("a", "cancelled"), job("b", None), job("c", "skipped")]) == ""

    def test_should_escape_the_names(self) -> None:
        assert line([job("a <b> & c")]) == "Failed job: a &lt;b&gt; &amp; c."


class TestStopped:
    """Tests for the line that names the stopped agent jobs."""

    def test_should_give_the_cause_and_how_to_run_again(self) -> None:
        jobs = [job("a", "failure", LIMIT), job("b", "failure", LOGIN), job("c")]
        assert stopped(jobs) == (
            "Stopped at a usage limit: a. Stopped when Claude rejected the login: b. "
            + RERUN
        )

    def test_should_say_nothing_for_other_failures(self) -> None:
        assert stopped([job("a"), job("b", "success")]) == ""

    def test_should_name_the_steps_of_the_agent_workflow(self) -> None:
        agent = yaml.safe_load((GITHUB / "workflows/agent.yaml").read_text())
        steps = {s.get("name") for j in agent["jobs"].values() for s in j["steps"]}
        assert set(STOPS) <= steps
        assert set(agent_progress.STOPS) == set(STOPS)


class Harness:
    """Runs the post step of a workflow with a fake `gh` and a `curl` that keeps the
    body in a file."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.body = path / "body"
        self.body.touch()
        curl = self.gh.bin_dir / "curl"
        curl.write_text(f'#!/usr/bin/env bash\njq -r .text > "{self.body}"\n')
        curl.chmod(0o755)
        python = self.gh.bin_dir / "python3"
        python.symlink_to(sys.executable)
        self.env = {
            **os.environ,
            "PATH": f"{self.gh.bin_dir}:{os.environ['PATH']}",
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
            "GITHUB_SERVER_URL": "https://github.com",
            "GITHUB_RUN_ID": "7",
            "RUN_URL": RUN,
            "SLACK_WEBHOOK_URL": "https://slack.test",
        }

    def jobs(self, *jobs: dict[str, Any]) -> None:
        self.gh.serve("api */runs/7/jobs*", {"jobs": list(jobs)})

    def post(self, workflow: str, job: str, name: str, **env: str) -> str:
        text = (GITHUB / "workflows" / workflow).read_text()
        steps = yaml.safe_load(text)["jobs"][job]["steps"]
        [step] = [s for s in steps if s.get("name") == name]
        subprocess.run(
            ["bash", "-e", "-c", step["run"]],
            cwd=GITHUB.parent,
            env={**self.env, **env},
            check=True,
        )
        return self.body.read_text().rstrip("\n")


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestScript:
    def test_should_print_the_line_of_the_run(self, harness: Harness) -> None:
        harness.jobs(job("a", "failure", LIMIT))

        def run(*args: str) -> str:
            cmd = [sys.executable, str(SCRIPT), *args, "7"]
            return subprocess.check_output(cmd, env=harness.env, text=True).strip()

        assert run() == "Failed job: a."
        assert run("--stopped") == f"Stopped at a usage limit: a. {RERUN}"


class TestConsoleQA:
    """Tests for the text of the Console QA post."""

    def post(self, harness: Harness, result: str, *issues: dict[str, str]) -> str:
        harness.gh.serve("issue list", list(issues))
        args = ("agent.console-qa.yaml", "slack", "Post the issue link")
        return harness.post(*args, RESULT=result)

    def test_should_say_that_a_passed_run_filed_no_issue(
        self, harness: Harness
    ) -> None:
        text = self.post(harness, "success")
        assert text == f"Console QA: the run filed no issue. <{RUN}|Run>"

    def test_should_link_the_issue_of_a_passed_run(self, harness: Harness) -> None:
        issue = {"title": "QA", "url": "https://issue", "body": RUN}
        assert self.post(harness, "success", issue) == "Console QA: <https://issue|QA>"

    def test_should_say_that_the_run_failed(self, harness: Harness) -> None:
        harness.jobs(job("Agent / Run (claude)"), job("Post to Slack", None))
        assert self.post(harness, "failure") == (
            f"Console QA: the run failed. <{RUN}|Run>\n"
            "Failed job: Agent / Run (claude)."
        )

    def test_should_name_the_usage_limit_and_the_issue(self, harness: Harness) -> None:
        harness.jobs(job("Agent / Run (claude)", "failure", LIMIT))
        issue = {"title": "QA", "url": "https://issue", "body": RUN}
        assert self.post(harness, "failure", issue) == (
            f"Console QA: the run failed. <{RUN}|Run>\nIt filed <https://issue|QA>.\n"
            f"Stopped at a usage limit: Agent / Run (claude). {RERUN}"
        )

    def test_should_post_when_the_jobs_cannot_be_read(self, harness: Harness) -> None:
        assert self.post(harness, "failure") == (
            f"Console QA: the run failed. <{RUN}|Run>"
        )


class TestLint:
    def test_should_name_the_usage_limit(self, harness: Harness) -> None:
        harness.jobs(job("Agent / Run (claude)", "failure", LIMIT))
        args = ("agent.lint.yaml", "report", "Post the report to Slack")
        assert harness.post(*args, RESULT="failure", REPORT="") == (
            "*Weekly lint pass*\nThe weekly lint pass did not finish (failure). "
            f"Stopped at a usage limit: Agent / Run (claude). {RERUN}\n<{RUN}|Run>"
        )


class TestHITL:
    """Tests for the text of the HITL post."""

    ARGS = ("test.hitl.yaml", "notify", "Post the failure to Slack")

    def test_should_name_the_failed_job(self, harness: Harness) -> None:
        harness.jobs(job("Test (synnax-server-1)"), job("Notify Slack", None))
        assert harness.post(*self.ARGS, HOLDERS="") == (
            f"HITL tests failed: {RUN}\nFailed job: Test (synnax-server-1)."
        )

    def test_should_post_when_the_jobs_cannot_be_read(self, harness: Harness) -> None:
        assert harness.post(*self.ARGS, HOLDERS="") == f"HITL tests failed: {RUN}"

    def test_should_keep_the_text_for_hardware_in_use(self, harness: Harness) -> None:
        harness.jobs(job("Test (synnax-server-1)"))
        assert harness.post(*self.ARGS, HOLDERS="x") == (
            f"HITL tests did not run. The hardware is in use by: x. {RUN}"
        )
