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
RETRY = re.compile(r"steps\.([\w-]+)\.outcome == 'failure'")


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


def is_checkout(step: dict[str, Any]) -> bool:
    return "actions/checkout" in str(step.get("uses", ""))


def is_retry(step: dict[str, Any]) -> bool:
    return bool(RETRY.fullmatch(str(step.get("if", ""))))


def checkout_before(
    workflow: str, job: str, name: str
) -> tuple[dict[str, Any], bool, dict[str, Any]] | None:
    steps = yaml.safe_load((WORKFLOWS / workflow).read_text())["jobs"][job]["steps"]
    last = None
    for i, step in enumerate(steps):
        if str(step.get("name")) == name:
            return None if last is None else (last[0], last[1], step)
        # A retry runs only when the checkout before it failed, so that checkout
        # decides the paths.
        if is_checkout(step) and not is_retry(step):
            last = (step, i == 0)
    raise AssertionError(f"no step {name}")


def sparse_checkouts() -> list[tuple[str, str, int]]:
    found = []
    for path in sorted(WORKFLOWS.glob("*.yaml")):
        workflow = yaml.safe_load(path.read_text())
        for job, spec in (workflow.get("jobs") or {}).items():
            for i, step in enumerate(spec.get("steps") or []):
                sparse = "sparse-checkout" in (step.get("with") or {})
                if is_checkout(step) and sparse and not is_retry(step):
                    found.append((path.name, job, i))
    return found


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


class TestSparseCheckouts:
    """A sparse checkout fetches its blobs in `git checkout`, which the action does
    not retry. When the TLS handshake of that fetch stalls, Git waits for curl's
    300 s connect timeout, and no Git setting makes it shorter. So each sparse
    checkout stops after one minute, and a second checkout runs when it fails."""

    def test_should_find_the_sparse_checkouts(self) -> None:
        assert len(sparse_checkouts()) > 50

    @pytest.mark.parametrize(("workflow", "job", "index"), sparse_checkouts())
    def test_should_retry_a_sparse_checkout_that_fails_or_stalls(
        self, workflow: str, job: str, index: int
    ) -> None:
        steps = yaml.safe_load((WORKFLOWS / workflow).read_text())["jobs"][job]["steps"]
        first = steps[index]
        assert first.get("timeout-minutes") == 1
        assert first.get("continue-on-error") is True
        assert index + 1 < len(steps)
        retry = steps[index + 1]
        assert retry.get("if") == f"steps.{first['id']}.outcome == 'failure'"
        assert retry.get("uses") == first["uses"]
        assert retry.get("with") == first["with"]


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
