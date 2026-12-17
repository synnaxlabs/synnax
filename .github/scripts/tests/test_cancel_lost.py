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
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest

import cancel_lost
from cancel_lost import limits, lost, sweep

REPO = "synnaxlabs/synnax"
CI = ".github/workflows/ci.yaml"
# Job 154046865475 of run 49976341500 on 2026-12-17: its runner stopped answering in
# Set up pnpm and Node.js at 04:32, and the job stayed in progress until a person
# cancelled the run at 05:20.
STARTED = "2026-12-17T04:32:21Z"
NOW = datetime(2026, 12, 17, 4, 48, tzinfo=UTC)
TS = """
jobs:
  test:
    steps:
      - name: Checkout repository
        uses: actions/checkout@v7
      - name: Set up pnpm and Node.js
        uses: ./.github/actions/setup-pnpm
        timeout-minutes: 10
"""
WORKFLOWS = {
    "ci.yaml": """
jobs:
  freighter-ts:
    uses: ./.github/workflows/test.ts.yaml
""",
    "test.ts.yaml": TS,
}
RUN = {
    "id": 49976341500,
    "event": "pull_request",
    "run_attempt": 1,
    "head_sha": "a" * 40,
    "path": CI,
    "html_url": f"https://github.com/{REPO}/actions/runs/49976341500",
}


def job(
    step: str = "Set up pnpm and Node.js", started: str = STARTED
) -> dict[str, Any]:
    steps = [
        {"name": "Checkout repository", "status": "COMPLETED", "startedAt": STARTED},
        {"name": step, "status": "IN_PROGRESS", "startedAt": started},
        {"name": "Test", "status": "PENDING", "startedAt": None},
    ]
    return {
        "name": "Freighter (TypeScript) / Test (ubuntu-latest, Node 22.22.2)",
        "steps": {"nodes": steps},
    }


LOST = job()


class Api:
    """Records gh api calls and answers them in order. An answer that is an exception
    is raised."""

    def __init__(self, *answers: str | Exception) -> None:
        self.answers = list(answers)
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args)
        answer = self.answers.pop(0)
        if isinstance(answer, Exception):
            raise answer
        return answer


def runs(*items: dict[str, Any]) -> str:
    return "".join(json.dumps(r) + "\n" for r in items)


def checks(*jobs: dict[str, Any]) -> str:
    suite = {"checkSuite": {"checkRuns": {"nodes": list(jobs)}}}
    return json.dumps({"data": {"resource": suite}})


def tree(workflows: dict[str, str]) -> str:
    entries: list[dict[str, Any]] = [
        {"name": n, "object": {"text": t}} for n, t in workflows.items()
    ]
    entries.append({"name": "README", "object": None})
    return json.dumps({"data": {"repository": {"object": {"entries": entries}}}})


def failed() -> subprocess.CalledProcessError:
    return subprocess.CalledProcessError(1, ["gh", "api"])


def test_limits_follows_the_called_workflows() -> None:
    assert limits(WORKFLOWS, CI) == {"Set up pnpm and Node.js": 10}


def test_limits_skips_a_workflow_the_run_does_not_call() -> None:
    assert limits(WORKFLOWS | {"nightly.yaml": TS.replace("10", "30")}, CI) == {
        "Set up pnpm and Node.js": 10
    }


def test_limits_takes_the_largest_limit_of_a_name() -> None:
    raised = TS.replace("timeout-minutes: 10", "timeout-minutes: 20")
    workflows = WORKFLOWS | {
        "ci.yaml": WORKFLOWS["ci.yaml"]
        + "  other:\n    uses: ./.github/workflows/raised.yaml\n",
        "raised.yaml": raised,
    }
    assert limits(workflows, CI) == {"Set up pnpm and Node.js": 20}


def test_limits_drops_a_name_that_a_step_uses_with_no_number_limit() -> None:
    for limit in (
        "",
        "timeout-minutes: ${{ inputs.timeout }}",
        "timeout-minutes: true",
    ):
        other = TS.replace("timeout-minutes: 10", limit)
        workflows = WORKFLOWS | {
            "ci.yaml": WORKFLOWS["ci.yaml"]
            + "  other:\n    uses: ./.github/workflows/other.yaml\n",
            "other.yaml": other,
        }
        assert limits(workflows, CI) == {}, limit
        assert limits(workflows | {"other.yaml": TS, "test.ts.yaml": other}, CI) == {}


def test_limits_skips_a_name_with_an_expression() -> None:
    text = TS.replace("Set up pnpm and Node.js", "Set up ${{ matrix.os }}")
    assert limits({"ci.yaml": text}, CI) == {}


def test_limits_is_empty_for_a_workflow_outside_the_directory() -> None:
    assert limits(WORKFLOWS, "dynamic/github-code-scanning/codeql") == {}


def test_limits_reads_a_called_workflow_once() -> None:
    loop = "jobs:\n  again:\n    uses: ./.github/workflows/ci.yaml\n"
    assert limits({"ci.yaml": loop}, CI) == {}


def test_lost_finds_a_step_past_its_limit_and_grace() -> None:
    limit = {"Set up pnpm and Node.js": 10}
    assert lost([LOST], limit, NOW) == (LOST["name"], "Set up pnpm and Node.js", 10)


def test_lost_waits_for_the_grace() -> None:
    limit = {"Set up pnpm and Node.js": 10}
    assert lost([LOST], limit, datetime(2026, 12, 17, 4, 47, tzinfo=UTC)) is None


def test_lost_skips_a_step_with_no_limit() -> None:
    assert lost([LOST], {"Test": 10}, NOW) is None


def test_lost_skips_a_step_not_in_progress() -> None:
    done = job()
    done["steps"]["nodes"][1]["status"] = "COMPLETED"
    assert lost([done], {"Set up pnpm and Node.js": 10}, NOW) is None


def test_sweep_cancels_a_pull_request_run_with_a_lost_runner() -> None:
    read = Api(runs(RUN), checks(LOST), tree(WORKFLOWS))
    write = Api("")
    lines, ok = sweep(read, write, REPO, "main", WORKFLOWS, NOW)
    assert ok
    assert lines == [
        f"Cancelled run {RUN['id']}: Set up pnpm and Node.js in {LOST['name']} ran "
        f"past its 10-minute limit, so its runner is lost. {RUN['html_url']}"
    ]
    assert write.calls == [
        (f"repos/{REPO}/actions/runs/{RUN['id']}/cancel", "-X", "POST")
    ]
    assert f"expression={RUN['head_sha']}:.github/workflows" in read.calls[2]


def test_sweep_leaves_a_run_with_no_lost_runner() -> None:
    read = Api(runs(RUN), checks(job(started="2026-12-17T04:40:00Z")))
    write = Api()
    assert sweep(read, write, REPO, "main", WORKFLOWS, NOW) == ([], True)
    assert write.calls == []


def test_sweep_keeps_a_run_whose_commit_raised_the_limit() -> None:
    raised = WORKFLOWS | {"test.ts.yaml": TS.replace("10", "30")}
    read = Api(runs(RUN), checks(LOST), tree(raised))
    write = Api()
    assert sweep(read, write, REPO, "main", WORKFLOWS, NOW) == ([], True)
    assert write.calls == []


def test_sweep_keeps_a_run_whose_commit_has_no_workflows() -> None:
    empty = json.dumps({"data": {"repository": {"object": None}}})
    read = Api(runs(RUN), checks(LOST), empty)
    write = Api()
    assert sweep(read, write, REPO, "main", WORKFLOWS, NOW) == ([], True)


def test_sweep_starts_merge_rerun_before_it_cancels_a_merge_group() -> None:
    group = RUN | {"event": "merge_group"}
    read = Api(runs(group), checks(LOST), tree(WORKFLOWS))
    write = Api("", "")
    lines, ok = sweep(read, write, REPO, "main", WORKFLOWS, NOW)
    assert ok
    assert len(lines) == 1
    assert write.calls[0] == (
        f"repos/{REPO}/actions/workflows/merge.rerun.yaml/dispatches",
        *("-X", "POST", "-f", "ref=main", "-f", f"inputs[run]={RUN['id']}"),
    )
    assert write.calls[1][0].endswith("/cancel")


def test_sweep_cancels_a_merge_group_when_merge_rerun_fails_to_start(
    capsys: pytest.CaptureFixture[str],
) -> None:
    group = RUN | {"event": "merge_group"}
    read = Api(runs(group), checks(LOST), tree(WORKFLOWS))
    write = Api(failed(), "")
    lines, ok = sweep(read, write, REPO, "main", WORKFLOWS, NOW)
    assert ok
    assert len(lines) == 1
    assert write.calls[1][0].endswith("/cancel")
    assert "Could not start Merge - Rerun" in capsys.readouterr().out


def test_sweep_does_not_rerun_a_later_attempt() -> None:
    group = RUN | {"event": "merge_group", "run_attempt": 2}
    read = Api(runs(group), checks(LOST), tree(WORKFLOWS))
    write = Api("")
    sweep(read, write, REPO, "main", WORKFLOWS, NOW)
    assert [c[0] for c in write.calls] == [
        f"repos/{REPO}/actions/runs/{RUN['id']}/cancel"
    ]


def test_sweep_goes_on_after_a_failed_request(
    capsys: pytest.CaptureFixture[str],
) -> None:
    other = RUN | {"id": 7, "html_url": "https://github.com/x/y/actions/runs/7"}
    read = Api(runs(RUN, other), failed(), checks(LOST), tree(WORKFLOWS))
    write = Api("")
    lines, ok = sweep(read, write, REPO, "main", WORKFLOWS, NOW)
    assert not ok
    assert len(lines) == 1
    assert lines[0].startswith("Cancelled run 7:")
    assert f"Could not check or cancel run {RUN['id']}" in capsys.readouterr().out


def test_sweep_reports_a_failed_cancel() -> None:
    read = Api(runs(RUN), checks(LOST), tree(WORKFLOWS))
    write = Api(failed())
    assert sweep(read, write, REPO, "main", WORKFLOWS, NOW) == ([], False)


def test_main_reads_the_workflows_and_exits_1_on_a_failed_request(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    for name, text in WORKFLOWS.items():
        (tmp_path / name).write_text(text)
    (tmp_path / "notes.txt").write_text("not a workflow")
    seen: dict[str, Any] = {}

    def fake(
        read: Any, write: Any, repo: str, branch: str, workflows: dict[str, str], _: Any
    ) -> tuple[list[str], bool]:
        seen.update(repo=repo, branch=branch, workflows=workflows)
        seen.update(read=read("r"), write=write("w"))
        return ["Cancelled run 1"], False

    def gh(*args: str, retry: bool) -> str:
        return f"{args[0]} retry={retry}"

    monkeypatch.setattr(cancel_lost, "sweep", fake)
    monkeypatch.setattr(cancel_lost, "_gh", gh)
    monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
    monkeypatch.setenv("DEFAULT_BRANCH", "main")
    with pytest.raises(SystemExit) as e:
        cancel_lost.main(["cancel_lost.py", str(tmp_path)])
    assert e.value.code == 1
    assert seen == {
        "repo": REPO,
        "branch": "main",
        "workflows": WORKFLOWS,
        "read": "r retry=True",
        "write": "w retry=False",
    }
    assert capsys.readouterr().out == "Cancelled run 1\n"


def test_gh_calls_gh_api_or_the_retry_wrapper(monkeypatch: pytest.MonkeyPatch) -> None:
    seen: list[list[str]] = []

    def run(cmd: list[str], **_: Any) -> subprocess.CompletedProcess[str]:
        seen.append(cmd)
        return subprocess.CompletedProcess(cmd, 0, stdout="out")

    monkeypatch.setattr(subprocess, "run", run)
    assert cancel_lost._gh("x", retry=False) == "out"
    assert cancel_lost._gh("x", retry=True) == "out"
    assert seen[0] == ["gh", "api", "x"]
    assert seen[1][0].endswith("gh_api.sh")
    assert seen[1][1:] == ["x"]
