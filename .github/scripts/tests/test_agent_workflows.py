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
from scripts_common import write_stubs

import rerun_ci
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
    write_stubs(tmp_path / "agent", {"run": '#!/bin/sh\nprintf "%s\\n" "$@"\n'})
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


def fake_scripts(tmp_path: Path, **scripts: str) -> Path:
    """Writes fake scripts into tmp_path/.github/scripts and returns the log that each
    fake writes its name and arguments to."""
    log = tmp_path / "calls"
    log.touch()
    stubs = {
        name: f'#!/bin/sh\necho "{name} $*" >> "{log}"\n{out}\n'
        for name, out in scripts.items()
    }
    write_stubs(tmp_path / ".github" / "scripts", stubs)
    return log


class TestReviewMergeAuto:
    """Tests for Relay - Review, which leaves Merge - Auto of an approval with a body to
    the step that wakes Agent - Shepherd."""

    def run(
        self,
        tmp_path: Path,
        job: str,
        step: str,
        gate: str = "echo run",
        writers: str = "cat > /dev/null; echo '[\"someone\"]'",
        **env: str,
    ) -> tuple[int, list[str]]:
        """Runs a step and returns its exit code and the scripts and workflows it
        called, without the lookup of the reviewer."""
        log = fake_scripts(
            tmp_path,
            **{"agent_gate.sh": gate, "gh_api.sh": "", "writers.sh": writers},
        )
        steps = load("relay.review.yaml")["jobs"][job]["steps"]
        [script] = [s["run"] for s in steps if s["name"] == step]
        done = subprocess.run(
            ["bash", "-e", "-c", script],
            env={"PATH": "/usr/bin:/bin", "PR": "7", **env},
            cwd=tmp_path,
            capture_output=True,
            text=True,
        )
        calls = []
        for line in log.read_text().splitlines():
            name, *args = line.split()
            if name == "writers.sh":
                continue
            calls.append(args[0].split("/")[-2] if name == "gh_api.sh" else name)
        return done.returncode, calls

    def relay(self, tmp_path: Path, state: str, body: str) -> list[str]:
        code, calls = self.run(
            tmp_path, "relay", "Start Merge - Auto", STATE=state, BODY=body
        )
        assert code == 0
        return calls

    def wake(
        self,
        tmp_path: Path,
        gate: str,
        merge: str = "true",
        body: str = "nit",
        kind: str = "User",
        **run: str,
    ) -> tuple[int, list[str]]:
        return self.run(
            tmp_path,
            "shepherd",
            "Start Agent - Shepherd",
            gate,
            STATE="approved",
            BODY=body,
            MERGE=merge,
            KIND=kind,
            REVIEWER="someone",
            **run,
        )

    def test_should_leave_merge_auto_of_an_approval_body_to_the_shepherd_job(
        self, tmp_path: Path
    ) -> None:
        assert self.relay(tmp_path, "approved", "nit: rename x") == []

    @pytest.mark.parametrize(
        ("state", "body"),
        [("approved", ""), ("approved", " \n\t "), ("changes_requested", "A bug.")],
    )
    def test_should_start_merge_auto_for_any_other_verdict(
        self, tmp_path: Path, state: str, body: str
    ) -> None:
        assert self.relay(tmp_path, state, body) == ["merge.auto.yaml"]

    def test_should_start_only_the_shepherd_when_it_runs(self, tmp_path: Path) -> None:
        assert self.wake(tmp_path, "echo run") == (
            0,
            ["agent_gate.sh", "agent.shepherd.yaml"],
        )

    def test_should_start_nothing_for_a_reviewer_without_write_access(
        self, tmp_path: Path
    ) -> None:
        assert self.wake(tmp_path, "echo run", writers="echo '[]'") == (0, [])

    def test_should_not_start_the_shepherd_when_the_permission_cannot_be_read(
        self, tmp_path: Path
    ) -> None:
        code, calls = self.wake(tmp_path, "echo run", writers="exit 1")
        assert code != 0
        assert calls == ["merge.auto.yaml"]

    def test_should_start_the_shepherd_for_sedosaur(self, tmp_path: Path) -> None:
        assert self.wake(
            tmp_path, "echo run", merge="false", kind="Bot", writers="echo '[]'"
        ) == (0, ["agent_gate.sh", "agent.shepherd.yaml"])

    def test_should_start_merge_auto_when_the_shepherd_skips(
        self, tmp_path: Path
    ) -> None:
        assert self.wake(tmp_path, "echo skip closed") == (
            0,
            ["agent_gate.sh", "merge.auto.yaml"],
        )

    def test_should_start_merge_auto_when_the_gate_fails(self, tmp_path: Path) -> None:
        code, calls = self.wake(tmp_path, "exit 1")
        assert code != 0
        assert calls == ["agent_gate.sh", "merge.auto.yaml"]

    def test_should_not_start_merge_auto_for_another_review(
        self, tmp_path: Path
    ) -> None:
        assert self.wake(tmp_path, "echo skip closed", merge="false") == (
            0,
            ["agent_gate.sh"],
        )

    def test_should_start_nothing_for_a_blank_approval(self, tmp_path: Path) -> None:
        assert self.wake(tmp_path, "echo run", body=" \n ") == (0, [])

    def test_should_defer_only_a_submitted_approval_of_a_bot_pull_request(
        self,
    ) -> None:
        steps = load("relay.review.yaml")["jobs"]["shepherd"]["steps"]
        [merge] = [s["env"]["MERGE"] for s in steps if "env" in s]
        for term in (
            "github.event.action == 'submitted'",
            "github.event.review.state == 'approved'",
            'contains(fromJSON(\'["synnax-claude-code[bot]", "dependabot[bot]"]\'), '
            "github.event.pull_request.user.login)",
        ):
            assert term in " ".join(merge.split()), term


class TestReviewScripts:
    """Tests for the scripts that give Agent - Shepherd the review text."""

    def test_should_keep_the_scripts_before_the_pull_request_checkout(self) -> None:
        names = list(steps())
        assert names.index("Keep the wrapper") < names.index(
            "Check out the pull request"
        )
        assert (
            'cp -R .github/scripts "$RUNNER_TEMP/scripts"'
            in (steps()["Keep the wrapper"]["run"])
        )

    def test_should_send_the_agent_to_the_kept_scripts(self) -> None:
        prompt = (WORKFLOWS.parent / "agents" / "shepherd.md").read_text()
        for script in ("review_threads.sh", "outside_diff.sh"):
            assert f"$RUNNER_TEMP/scripts/{script}" in prompt
            assert f".github/scripts/{script}" not in prompt


class TestClosedPullRequest:
    """Tests for a job whose pull request closed while it waited for a runner."""

    def test_should_check_out_with_the_kept_script(self) -> None:
        step = steps()["Check out the pull request"]
        assert step["id"] == "pull"
        assert step["run"] == '"$RUNNER_TEMP/scripts/checkout_pull.sh" "$PR"'

    @pytest.mark.parametrize(
        "name", ["Set up the task", "Read the Claude login", "Run the agent"]
    )
    def test_should_run_no_agent(self, name: str) -> None:
        assert "steps.pull.outputs.closed != 'true'" in steps()[name]["if"]


class TestShepherdMergeAuto:
    """Tests for the Agent - Shepherd run that starts Merge - Auto after it answers a
    review body."""

    def outputs(self, tmp_path: Path, verdict: str, work: str) -> list[str]:
        fake_scripts(
            tmp_path,
            **{
                "agent_gate.sh": f"echo {verdict}",
                "shepherd_work.sh": f"printf '{work}'",
            },
        )
        (tmp_path / ".github" / "agents").mkdir()
        (tmp_path / ".github" / "agents" / "shepherd.md").write_text("Prompt\n")
        bin_dir = write_stubs(tmp_path / "bin", {"gh": "#!/bin/sh\n"})
        output = tmp_path / "output"
        output.touch()
        steps = load("agent.shepherd.run.yaml")["jobs"]["gate"]["steps"]
        [step] = [s for s in steps if s.get("id") == "gate"]
        env = {
            "PATH": f"{bin_dir}:/usr/bin:/bin",
            "PR": "7",
            "CAP": "5",
            "GITHUB_OUTPUT": str(output),
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
            "GITHUB_SERVER_URL": "https://github.com",
            "GITHUB_RUN_ID": "1",
        }
        done = subprocess.run(
            ["bash", "-e", "-c", step["run"]],
            env=env,
            cwd=tmp_path,
            capture_output=True,
            text=True,
        )
        assert done.returncode == 0, done.stderr
        return [line for line in output.read_text().splitlines() if "=" in line]

    REVIEW = "review 1 2026-01-01T00:00:00Z https://github.com/x\\n"

    def test_should_flag_merge_auto_for_review_work(self, tmp_path: Path) -> None:
        assert "merge=true" in self.outputs(tmp_path, "run 1", self.REVIEW)

    def test_should_flag_merge_auto_when_the_agents_stop(self, tmp_path: Path) -> None:
        assert self.outputs(tmp_path, "stop", self.REVIEW) == ["merge=true"]

    def test_should_flag_merge_auto_when_the_agents_stop_on_other_work(
        self, tmp_path: Path
    ) -> None:
        assert self.outputs(tmp_path, "stop", "threads 2\\n") == ["merge=true"]

    def test_should_start_no_agent_for_a_removal_by_the_review_gate(
        self, tmp_path: Path
    ) -> None:
        assert self.outputs(tmp_path, "run 1", "queue-gate\\n") == ["merge=true"]

    def test_should_give_the_agent_no_removal_by_the_review_gate(
        self, tmp_path: Path
    ) -> None:
        outputs = self.outputs(tmp_path, "run 1", "queue-gate\\n" + self.REVIEW)
        assert outputs[:2] == ["merge=true", "run=true"]
        prompt = (tmp_path / "output").read_text()
        assert "queue-gate" not in prompt
        assert "review 1 " in prompt

    def test_should_not_flag_merge_auto_without_review_work(
        self, tmp_path: Path
    ) -> None:
        assert "merge=true" not in self.outputs(tmp_path, "run 1", "threads 2\\n")

    def test_should_start_merge_auto_after_the_agent_even_when_it_fails(
        self,
    ) -> None:
        job = load("agent.shepherd.run.yaml")["jobs"]["merge"]
        assert job["needs"] == ["gate", "agent"]
        assert " ".join(job["if"].split()) == (
            "always() && (needs.gate.outputs.merge == 'true' || "
            "needs.gate.result != 'success')"
        )
        assert "merge.auto.yaml" in job["steps"][-1]["run"]

    def test_should_start_check_review_after_the_agent_answers(self) -> None:
        """Should report the Review gate again, since the answer is a comment, which
        starts no workflow."""
        job = load("agent.shepherd.run.yaml")["jobs"]["merge"]
        runs = [step["run"] for step in job["steps"] if "run" in step]
        assert "check.review.yaml" in runs[0]
        assert job["permissions"] == {"actions": "write", "contents": "read"}


class TestShepherdDispatches:
    """Tests for the workflows that Agent - Shepherd run starts after the agent."""

    @pytest.mark.parametrize(
        ("job", "step", "workflow"),
        [
            ("rerun", "Start Agent - Rerun", "agent.rerun.yaml"),
            ("requeue", "Start Merge - Auto", "merge.auto.yaml"),
            ("merge", "Start Check - Review", "check.review.yaml"),
            ("merge", "Start Merge - Auto", "merge.auto.yaml"),
        ],
    )
    def test_should_dispatch_again_after_a_github_fault(
        self, tmp_path: Path, job: str, step: str, workflow: str
    ) -> None:
        log = tmp_path / "calls"
        gh = f"""#!/bin/sh
echo "$*" >> "{log}"
[ "$(wc -l < "{log}")" -gt 1 ] && exit 0
echo "gh: Failed to run workflow dispatch (HTTP 500)" >&2
exit 1
"""
        bin_dir = write_stubs(tmp_path / "bin", {"gh": gh})
        steps = load("agent.shepherd.run.yaml")["jobs"][job]["steps"]
        [script] = [s["run"] for s in steps if s["name"] == step]
        done = subprocess.run(
            ["bash", "-e", "-c", script],
            env={
                "PATH": f"{bin_dir}:/usr/bin:/bin",
                "GH_API_RETRY_DELAY": "0",
                "GITHUB_REPOSITORY": "o/r",
                "CI": "1 2",
                "PR": "7",
                "REF": "main",
            },
            cwd=WORKFLOWS.parents[1],
            capture_output=True,
            text=True,
        )
        assert done.returncode == 0, done.stderr
        first, second = log.read_text().splitlines()
        assert first == second
        assert f"repos/o/r/actions/workflows/{workflow}/dispatches" in first


class TestShepherdRerun:
    """Tests for the rerun of a failed CI run that Agent - Shepherd run asks for."""

    def test_should_start_a_run_that_waits_for_the_ci_run(self, tmp_path: Path) -> None:
        """Should hold no turn of the pull request, since the CI run can still be
        active."""
        log = tmp_path / "calls"
        gh = f'#!/bin/sh\nprintf "%s\\n" "$@" > "{log}"\n'
        bin_dir = write_stubs(tmp_path / "bin", {"gh": gh})
        steps = load("agent.shepherd.run.yaml")["jobs"]["rerun"]["steps"]
        [step] = [s for s in steps if "run" in s]
        subprocess.run(
            ["bash", "-e", "-c", step["run"]],
            env={
                "PATH": f"{bin_dir}:/usr/bin:/bin",
                "GITHUB_REPOSITORY": "synnaxlabs/synnax",
                "CI": "51845674000 2",
                "PR": "7",
                "REF": "main",
            },
            cwd=WORKFLOWS.parents[1],
            check=True,
        )
        args = log.read_text().splitlines()
        workflow = "actions/workflows/agent.rerun.yaml/dispatches"
        assert f"repos/synnaxlabs/synnax/{workflow}" in args
        inputs = {a for a in args if a.startswith("inputs[")}
        assert inputs == {
            "inputs[pr]=7",
            "inputs[run]=51845674000",
            "inputs[attempt]=2",
        }
        known = load("agent.rerun.yaml")[True]["workflow_dispatch"]["inputs"]
        assert set(known) == {"pr", "run", "attempt"}

    def test_should_give_the_wait_time_to_end_by_itself(self) -> None:
        job = load("agent.rerun.yaml")["jobs"]["rerun"]
        assert job["timeout-minutes"] * 60 > rerun_ci.POLL * rerun_ci.POLLS


class TestReviewCommentRelay:
    """Tests for Relay - Review comment, which sends Sedosaur a reply on a finding."""

    def relay(
        self, tmp_path: Path, author: str = "sedosaur[bot]", access: str = "write"
    ) -> tuple[int, list[str]]:
        """Runs the step with a gh whose first dispatch gets an HTTP 500. Returns its
        exit code and the path of each request."""
        log = tmp_path / "log"
        write_stubs(
            tmp_path / "bin",
            {
                "gh": f"""#!/bin/bash
for arg in "$@"; do case "$arg" in repos/*) path=$arg ;; esac; done
echo "$path" >> "{log}"
case "$path" in
  */comments/*) echo "{author}" ;;
  */permission) echo "{access}" ;;
  */dispatches)
    [ "$(grep -c dispatches "{log}")" -gt 1 ] && exit 0
    echo "gh: Failed to run workflow dispatch (HTTP 500)" >&2
    exit 1 ;;
esac
"""
            },
        )
        steps = load("relay.review-comment.yaml")["jobs"]["dismiss"]["steps"]
        [script] = [s["run"] for s in steps if "run" in s]
        done = subprocess.run(
            ["bash", "-e", "-c", script],
            env={
                "PATH": f"{tmp_path / 'bin'}:/usr/bin:/bin",
                "GH_API_RETRY_DELAY": "0",
                "GH_REPO": "o/r",
                "PR": "7",
                "REF": "main",
                "COMMENT": "2",
                "THREAD": "1",
                "LOGIN": "someone",
                "KIND": "User",
            },
            cwd=WORKFLOWS.parents[1],
            capture_output=True,
            text=True,
        )
        return done.returncode, log.read_text().splitlines()

    def test_should_dispatch_again_after_a_github_fault(self, tmp_path: Path) -> None:
        dispatch = "repos/o/r/actions/workflows/dismiss.sedosaur.yaml/dispatches"
        assert self.relay(tmp_path) == (
            0,
            [
                "repos/o/r/pulls/comments/1",
                "repos/o/r/collaborators/someone/permission",
                dispatch,
                dispatch,
            ],
        )

    @pytest.mark.parametrize(
        ("author", "access"), [("someone", "write"), ("sedosaur[bot]", "read")]
    )
    def test_should_dispatch_nothing_for_another_reply(
        self, tmp_path: Path, author: str, access: str
    ) -> None:
        code, calls = self.relay(tmp_path, author, access)
        assert code == 0
        assert not any("dispatches" in c for c in calls)

    def test_should_run_only_scripts_of_the_default_branch(self) -> None:
        steps = load("relay.review-comment.yaml")["jobs"]["dismiss"]["steps"]
        refs = [s["with"]["ref"] for s in steps if "uses" in s]
        assert refs == ["${{ github.event.repository.default_branch }}"] * 3


class TestReviewGateOfBodies:
    """Tests for the workflows that report the Review gate when a review body of an
    agent pull request changes."""

    def test_should_start_check_review_on_a_person_s_edit(self) -> None:
        job = load("relay.review.yaml")["jobs"]["relay"]
        assert " ".join(job["if"].split()) == (
            "github.event.action != 'edited' || github.event.review.user.type == 'User'"
        )
        [relay] = [s for s in job["steps"] if s["name"] == "Relay the review"]
        assert "check.review.yaml" in relay["run"]
        assert "github.event.action" not in relay["if"]

    def test_should_start_merge_auto_for_no_edit(self) -> None:
        steps = load("relay.review.yaml")["jobs"]["relay"]["steps"]
        [merge] = [s for s in steps if s["name"] == "Start Merge - Auto"]
        condition = " ".join(merge["if"].split())
        assert "(github.event.action == 'dismissed' || (github.event.action == " in (
            condition
        )
        assert "github.event.action == 'submitted' && (" in condition

    def test_should_report_the_gate_of_a_queued_group_when_the_head_fails(
        self,
    ) -> None:
        steps = load("check.review.yaml")["jobs"]["gate"]["steps"]
        names = [s["name"] for s in steps]
        step = steps[
            names.index("Report the gate of a queued agent pull request again")
        ]
        assert names.index(step["name"]) > names.index("Report the review gate status")
        assert step["if"] == (
            "steps.report.outputs.state != '' && "
            "steps.report.outputs.state != 'success'"
        )
        assert "report_queue_gates.sh" in step["run"]

    @pytest.mark.parametrize(
        ("workflow", "job"),
        [("check.review.yaml", "gate"), ("check.review.queue.yaml", "gate")],
    )
    def test_should_give_the_agent_gate_the_agent_logins(
        self, workflow: str, job: str
    ) -> None:
        for step in load(workflow)["jobs"][job]["steps"]:
            if "check_review.sh" in step.get("run", "") or "queue_gate" in step.get(
                "run", ""
            ):
                assert step["env"]["AGENT_LOGINS"] == "${{ vars.AGENT_LOGINS }}"
