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
import time
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Any

import pytest
import yaml

from linear_comment import comment

WORKFLOWS = Path(__file__).resolve().parents[2] / "workflows"
WRAPPER = Path(__file__).resolve().parents[3] / "scripts" / "agent" / "agent.py"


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
        "PATCH_KEY": "public key",
    }
    script = steps()["Run the agent"]["run"]
    return subprocess.run(
        ["bash", "-e", "-c", script],
        env={**base, **env},
        capture_output=True,
        text=True,
    )


class TestNoWorkflowsPermission:
    def test_should_ask_no_token_of_an_agent_for_workflows(self) -> None:
        for path in WORKFLOWS.glob("agent*.yaml"):
            text = path.read_text()
            assert "permission-workflows" not in text, path.name
            assert "workflows: write" not in text, path.name
        assert '"workflows"' not in WRAPPER.read_text()

    def test_should_take_no_workflows_input(self) -> None:
        inputs = load("agent.yaml")[True]["workflow_call"]["inputs"]
        assert "workflows" not in inputs
        assert "workflows" not in load("agent.task.yaml")["jobs"]["task"]["with"]


class TestHeldChange:
    def test_should_have_the_wrapper_save_the_change_encrypted(
        self, tmp_path: Path
    ) -> None:
        done = run_agent_step(tmp_path)
        assert done.returncode == 0, done.stderr
        args = done.stdout.splitlines()
        assert args[args.index("--patch") + 1] == f"{tmp_path}/change"
        key = Path(args[args.index("--patch-key") + 1])
        assert key.read_text() == "public key\n"

    @pytest.mark.parametrize(
        "env", [{"OUTPUT": "report"}, {"PATCH_KEY": ""}], ids=["report", "no key"]
    )
    def test_should_save_no_change_of_a_report_or_without_a_key(
        self, tmp_path: Path, env: dict[str, str]
    ) -> None:
        done = run_agent_step(tmp_path, **env)
        assert "--patch" not in done.stdout.splitlines()

    def test_should_encrypt_to_the_transcript_key_of_a_public_agent(self) -> None:
        key = steps()["Run the agent"]["env"]["PATCH_KEY"]
        assert "vars.AGENT_TRANSCRIPT_PUBLIC_KEY" in key
        assert "inputs.recipient == ''" in key
        assert "inputs.handoff == ''" in key

    def test_should_upload_the_change_when_held_or_failed(self) -> None:
        upload = steps()["Upload the change"]
        assert upload["if"] == (
            "always() && (steps.agent.outputs.held != '' || failure())"
        )
        assert upload["with"]["path"] == "${{ runner.temp }}/change"
        assert upload["with"]["name"].startswith("agent-change-")
        order = list(steps())
        assert order.index("Upload the change") > order.index("Run the agent")

    def test_should_name_the_artifact_that_the_note_names(self) -> None:
        env = steps()["Run the agent"]["env"]
        assert env["CHECK_RUN_ID"] == "${{ job.check_run_id }}"
        name = steps()["Upload the change"]["with"]["name"]
        assert name == "agent-change-${{ job.check_run_id }}"

    def test_should_tell_the_issue_when_no_pr_carries_the_note(self) -> None:
        workflow = load("agent.yaml")
        assert workflow[True]["workflow_call"]["outputs"]["held"]["value"] == (
            "${{ jobs.run.outputs.held }}"
        )
        job = load("agent.task.yaml")["jobs"]["tell-linear"]
        assert "needs.task.outputs.held != ''" in job["if"]
        assert "needs.task.outputs.pr-url == ''" in job["if"]
        step = job["steps"][-1]
        assert step["env"]["BODY"] == "${{ needs.task.outputs.held }}"
        assert "linear_comment.py" in step["run"]


class TestLinearComment:
    def test_should_post_the_body_on_the_issue(self) -> None:
        sent: list[dict[str, Any]] = []

        def send(url: str, payload: dict[str, Any], headers: dict[str, str]) -> bytes:
            sent.append({"payload": payload, "headers": headers})
            return json.dumps({"data": {"commentCreate": {"success": True}}}).encode()

        @contextmanager
        def token() -> Iterator[str]:
            yield "t"

        comment("SY-42", "held", send=send, token=token)
        [call] = sent
        assert call["payload"]["variables"] == {
            "input": {"issueId": "SY-42", "body": "held"}
        }
        assert call["headers"] == {"Authorization": "Bearer t"}

    def test_should_refuse_a_key_that_is_not_an_issue(self) -> None:
        with pytest.raises(ValueError, match="not a Linear issue key"):
            comment("SY-42 }", "held")
