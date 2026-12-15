#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from pathlib import Path
from typing import Any

import pytest
import yaml

WORKFLOW = Path(__file__).resolve().parents[2] / "workflows" / "codeql.yaml"


def uploads(name: str) -> list[dict[str, Any]]:
    steps = yaml.safe_load(WORKFLOW.read_text())["jobs"]["analyze"]["steps"]
    return [s for s in steps if s.get("uses", "").startswith(f"github/{name}@")]


def event(name: str, action: str | None = None, **payload: Any) -> dict[str, Any]:
    if name == "pull_request":
        repo = {"full_name": "synnaxlabs/synnax"}
        payload["pull_request"] = {"number": 7, "head": {"repo": repo}}
    return {
        "event_name": name,
        "actor": "someone",
        "ref": "refs/heads/main",
        "repository": "synnaxlabs/synnax",
        "run_id": 99,
        "event": {"action": action, **payload},
    }


BODY_EDIT = event("pull_request", "edited", changes={"body": {"from": "old"}})
BASE_CHANGE = event(
    "pull_request", "edited", changes={"base": {"ref": {"from": "parent"}}}
)
PUSH = event("pull_request", "synchronize")


def evaluate(text: str, github: dict[str, Any], needs: dict[str, str]) -> Any:
    """Evaluates a workflow expression. The and, or, and not of Python return the same
    operand as those of GitHub, for the values the workflow uses."""
    needs_context = {job: {"result": result} for job, result in needs.items()}

    def token(match: re.Match[str]) -> str:
        found = match.group()
        if found in OPERATORS:
            return OPERATORS[found]
        if found.startswith("'"):
            return found
        value: Any = {"github": github, "needs": needs_context}
        for key in found.split("."):
            value = value.get(key) if isinstance(value, dict) else None
        return repr(value)

    source = re.sub(r"'[^']*'|cancelled\(\)|&&|\|\||!=|==|!|[a-z][\w.]*", token, text)
    return eval(source, {"__builtins__": {}})


OPERATORS = {
    "&&": " and ",
    "||": " or ",
    "!": " not ",
    "!=": "!=",
    "==": "==",
    "cancelled()": "False",
}


def render(text: str, github: dict[str, Any]) -> str:
    """Fills in each expression of a string."""
    return re.sub(r"\$\{\{(.*?)\}\}", lambda m: str(evaluate(m[1], github, {})), text)


def run(github: dict[str, Any], **results: str) -> dict[str, str]:
    """Returns the result of each job by the name of its check. A job that runs gets
    its result from results, or success."""
    jobs = yaml.safe_load(WORKFLOW.read_text())["jobs"]
    needs: dict[str, str] = {}
    checks: dict[str, str] = {}
    for key in ("changes", "analyze", "gate", "shepherd"):
        condition = jobs[key]["if"].removeprefix("${{").removesuffix("}}").strip()
        runs = evaluate(condition, github, needs)
        needs[key] = results.get(key, "success") if runs else "skipped"
        name = jobs[key]["name"]
        checks[name if "matrix." in name else render(name, github)] = needs[key]
    return checks


def group(github: dict[str, Any]) -> str:
    return render(yaml.safe_load(WORKFLOW.read_text())["concurrency"]["group"], github)


class TestCodeQLWorkflow:
    def test_should_start_on_an_edit(self) -> None:
        """Should keep the default types, and add the only event of a base change."""
        # YAML reads the on key as true.
        trigger = yaml.safe_load(WORKFLOW.read_text())[True]["pull_request"]
        assert trigger["types"] == ["opened", "synchronize", "reopened", "edited"]

    @pytest.mark.parametrize("github", [PUSH, BASE_CHANGE])
    def test_should_scan_a_push_and_a_base_change(self, github: dict[str, Any]) -> None:
        """Should run every job, and report the check the ruleset requires."""
        assert run(github) == {
            "Changes": "success",
            "Analyze (${{ matrix.language }})": "success",
            "CodeQL gate": "success",
            "Wake the shepherd": "success",
        }

    def test_should_run_the_gate_after_a_failed_base_change_scan(self) -> None:
        """Should run the gate, which then fails, when a job before it fails."""
        assert run(BASE_CHANGE, changes="failure", gate="failure")["CodeQL gate"] == (
            "failure"
        )

    def test_should_report_no_required_check_for_a_body_edit(self) -> None:
        """Should skip every job under a name that the ruleset does not require, since
        GitHub counts a skipped required check as passed. GitHub shows the name of a
        skipped job without filling in its expressions, so neither form may match."""
        assert yaml.safe_load(WORKFLOW.read_text())["jobs"]["gate"]["name"] != (
            "CodeQL gate"
        )
        checks = run(BODY_EDIT)
        assert set(checks.values()) == {"skipped"}
        assert "CodeQL gate (same base)" in checks
        assert "CodeQL gate" not in checks

    def test_should_report_the_gate_of_a_merge_group(self) -> None:
        """Should run only the gate for a merge group."""
        checks = run(event("merge_group", "checks_requested"))
        assert [c for c, result in checks.items() if result != "skipped"] == [
            "CodeQL gate"
        ]

    def test_should_not_cancel_a_scan_for_a_body_edit(self) -> None:
        """Should share a concurrency group between a push and a base change only."""
        assert group(PUSH) == group(BASE_CHANGE) == "codeql-7"
        assert group(BODY_EDIT) == "codeql-99"

    def test_should_keep_the_groups_of_other_events(self) -> None:
        """Should queue the pushes to a branch, and let every other run go alone."""
        assert group(event("push")) == "codeql-refs/heads/main"
        assert group(event("schedule")) == "codeql-99"

    def test_should_not_poll_for_an_empty_analysis(self) -> None:
        """Should upload an empty analysis without polling its processing, since the
        gate waits for the analysis of each language."""
        (upload,) = uploads("codeql-action/upload-sarif")
        assert upload["if"] == "env.PLACEHOLDER == 'true'"
        assert upload["with"]["wait-for-processing"] is False

    def test_should_wait_for_a_real_analysis(self) -> None:
        """Should keep the wait on a real analysis, so a processing failure fails the
        job at once."""
        (analyze,) = uploads("codeql-action/analyze")
        assert "wait-for-processing" not in (analyze.get("with") or {})
