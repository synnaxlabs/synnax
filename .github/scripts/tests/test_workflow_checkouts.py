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

WORKFLOWS = Path(__file__).resolve().parents[2] / "workflows"
# A status function lets a step run after an earlier step failed or was skipped.
STATUS = re.compile(r"\b(always|failure|cancelled)\(\)")


def conditions(step: dict[str, Any]) -> set[str]:
    """Returns the terms that the step's condition joins with &&."""
    text = str(step.get("if", "")).strip()
    text = text.removeprefix("${{").removesuffix("}}").strip()
    return {" ".join(t.split()) for t in text.split("&&") if t.strip()}


def covers(checkout: dict[str, Any], first: bool, step: dict[str, Any]) -> bool:
    """Tells whether the checkout runs on every path that runs the step."""
    ours = conditions(checkout)
    if ours == {"always()"} or (not ours and first):
        return True
    # The step runs only when every term of the checkout holds. Without a status
    # function, both also need every earlier step to pass.
    theirs = conditions(step)
    if not any(STATUS.search(t) for t in ours) and any(
        STATUS.search(t) for t in theirs
    ):
        return False
    return ours <= theirs


def calls() -> list[tuple[str, str, str]]:
    found = []
    for path in sorted(WORKFLOWS.glob("*.yaml")):
        workflow = yaml.safe_load(path.read_text())
        for job, spec in (workflow.get("jobs") or {}).items():
            for step in spec.get("steps") or []:
                run = str(step.get("run", ""))
                if ".github/scripts/gh_api.sh" in run or (
                    path.name == "agent.requeue.yaml" and ".github/scripts/" in run
                ):
                    found.append((path.name, job, str(step.get("name"))))
    return found


def checkout_before(
    workflow: str, job: str, name: str
) -> tuple[dict[str, Any], bool, dict[str, Any]] | None:
    steps = yaml.safe_load((WORKFLOWS / workflow).read_text())["jobs"][job]["steps"]
    last = None
    for i, step in enumerate(steps):
        if str(step.get("name")) == name:
            return None if last is None else (last[0], last[1], step)
        if "actions/checkout" not in str(step.get("uses", "")):
            continue
        # A second try that runs when the last checkout failed covers the same paths.
        if last is not None and last[0].get("continue-on-error") is True:
            retry = f"steps.{last[0].get('id')}.outcome == 'failure'"
            if conditions(step) == {retry}:
                continue
        last = (step, i == 0)
    raise AssertionError(f"no step {name}")


class TestWorkflowCheckouts:
    """Each step that runs a script from .github/scripts has it checked out."""

    @pytest.mark.parametrize(("workflow", "job", "name"), calls())
    def test_should_check_out_the_scripts_on_every_path_to_the_step(
        self, workflow: str, job: str, name: str
    ) -> None:
        found = checkout_before(workflow, job, name)
        if found is None:
            pytest.skip("the job checks out no scripts; another source provides them")
        checkout, first, step = found
        assert covers(checkout, first, step)


class TestHITLNotify:
    def test_should_post_even_when_the_check_for_an_earlier_post_fails(
        self,
    ) -> None:
        """The checkout may fail, and then the check fails too."""
        steps = yaml.safe_load((WORKFLOWS / "test.hitl.yaml").read_text())["jobs"][
            "notify"
        ]["steps"]
        [post] = [s for s in steps if s.get("name") == "Post the failure to Slack"]
        assert "!cancelled()" in conditions(post)
