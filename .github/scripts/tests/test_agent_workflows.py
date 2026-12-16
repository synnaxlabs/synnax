#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
import time
from pathlib import Path
from typing import Any

import pytest
import yaml

WORKFLOWS = Path(__file__).resolve().parents[2] / "workflows"
PATCH = "${{ runner.temp }}/change/change.patch"


def load(name: str) -> Any:
    return yaml.safe_load((WORKFLOWS / name).read_text())


def steps() -> dict[str, dict[str, Any]]:
    return {s.get("name"): s for s in load("agent.yaml")["jobs"]["run"]["steps"]}


def run_agent_step(tmp_path: Path, **env: str) -> subprocess.CompletedProcess[str]:
    """Runs the script of the step that starts the wrapper, with a fake wrapper that
    prints its arguments."""
    wrapper = tmp_path / "agent" / "run"
    wrapper.parent.mkdir()
    wrapper.write_text('#!/bin/sh\nprintf "%s\\n" "$@"\n')
    wrapper.chmod(0o755)
    base = {
        "PATH": "/usr/bin:/bin",
        "RUNNER_TEMP": str(tmp_path),
        "STARTED": str(int(time.time())),
        "BUDGET": "60",
        "AGENT": "claude",
        "OUTPUT": "pr",
        "PROMPT": "Fix CI",
        "RESUME": "0",
        "APP_CLIENT_ID": "Iv1.abc",
        "APP_KEY": "key",
    }
    script = steps()["Run the agent"]["run"]
    return subprocess.run(
        ["bash", "-e", "-c", script],
        env={**base, **env},
        capture_output=True,
        text=True,
    )


class TestWorkflowsPermission:
    def test_should_grant_workflows_on_the_task_path_alone(self) -> None:
        callers = {}
        for path in WORKFLOWS.glob("*.yaml"):
            for name, job in (yaml.safe_load(path.read_text())["jobs"] or {}).items():
                if "workflows" in job.get("with", {}):
                    callers[path.name, name] = job["uses"]
        assert callers == {
            ("agent.task.yaml", "task"): "./.github/workflows/agent.yaml"
        }

    def test_should_grant_workflows_only_for_a_pr_that_a_person_asked_for(
        self,
    ) -> None:
        grant = load("agent.task.yaml")["jobs"]["task"]["with"]["workflows"]
        assert "== 'pr'" in grant
        assert "!endsWith(github.actor, '[bot]')" in grant

    def test_should_grant_no_workflows_by_default(self) -> None:
        inputs = load("agent.yaml")[True]["workflow_call"]["inputs"]
        assert inputs["workflows"] == {
            "description": inputs["workflows"]["description"],
            "type": "boolean",
            "default": False,
        }

    def test_should_keep_the_token_of_the_steps_before_the_agent_narrow(self) -> None:
        mint = steps()["Mint the GitHub App token"]["with"]
        assert not any(k.startswith("permission-workflows") for k in mint)

    def test_should_pass_the_input_to_the_wrapper(self) -> None:
        env = steps()["Run the agent"]["env"]
        assert env["WORKFLOWS"] == "${{ inputs.workflows }}"

    @pytest.mark.parametrize(("workflows", "asks"), [("true", True), ("false", False)])
    def test_should_ask_the_wrapper_for_workflows_write_only_when_set(
        self, tmp_path: Path, workflows: str, asks: bool
    ) -> None:
        done = run_agent_step(tmp_path, WORKFLOWS=workflows)
        assert done.returncode == 0, done.stderr
        args = done.stdout.splitlines()
        assert ("--workflows" in args) == asks
        assert args[args.index("--app") + 1] == "Iv1.abc"

    @pytest.mark.parametrize(
        "env",
        [{"RECIPIENT": "key", "OUTPUT": "report"}, {"AGENT_HANDOFF": "handoff"}],
    )
    def test_should_refuse_workflows_for_a_private_or_handoff_agent(
        self, tmp_path: Path, env: dict[str, str]
    ) -> None:
        done = run_agent_step(tmp_path, WORKFLOWS="true", **env)
        assert done.returncode == 1
        assert "workflows takes no recipient and no handoff" in done.stdout


class TestChangePatch:
    def test_should_have_the_wrapper_save_the_change_before_the_push(
        self, tmp_path: Path
    ) -> None:
        done = run_agent_step(tmp_path, WORKFLOWS="false")
        args = done.stdout.splitlines()
        assert args[args.index("--patch") + 1] == f"{tmp_path}/change/change.patch"

    def test_should_save_no_change_of_a_report(self, tmp_path: Path) -> None:
        done = run_agent_step(tmp_path, WORKFLOWS="false", OUTPUT="report")
        assert "--patch" not in done.stdout.splitlines()

    def test_should_upload_the_change_when_the_run_fails(self) -> None:
        upload = steps()["Upload the change"]
        assert upload["if"] == (
            "failure() && inputs.handoff == '' && inputs.recipient == ''"
        )
        assert upload["with"]["path"] == PATCH
        assert upload["uses"].startswith("actions/upload-artifact@")
        order = list(steps())
        assert order.index("Upload the change") > order.index("Run the agent")
