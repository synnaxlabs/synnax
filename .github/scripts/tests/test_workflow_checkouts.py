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
# A try after the first runs only when the try before it failed.
RETRY = re.compile(r"^steps\.([\w-]+)\.outcome == 'failure'$")
TRIES = 3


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


def retries(step: dict[str, Any]) -> str | None:
    """Returns the id of the try that the step retries, if it is a retry."""
    for term in conditions(step):
        if m := RETRY.match(term):
            return m.group(1)
    return None


def checkout_before(
    workflow: str, job: str, name: str
) -> tuple[dict[str, Any], bool, dict[str, Any]] | None:
    steps = yaml.safe_load((WORKFLOWS / workflow).read_text())["jobs"][job]["steps"]
    last = None
    for i, step in enumerate(steps):
        if str(step.get("name")) == name:
            return None if last is None else (last[0], last[1], step)
        # The first try of a retried checkout stands for all of its tries.
        if is_checkout(step) and retries(step) is None:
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


def sparse_checkouts() -> list[tuple[str, str, int]]:
    """Finds the first try of each sparse checkout. A sparse checkout fetches its blobs
    in a second download that nothing retries. A blobless checkout of the whole tree
    fetches every blob in that download, which a step timeout cannot bound, so it is
    left out."""
    found = []
    for path in sorted(WORKFLOWS.glob("*.yaml")):
        workflow = yaml.safe_load(path.read_text())
        for job, spec in (workflow.get("jobs") or {}).items():
            for i, step in enumerate(spec.get("steps") or []):
                sparse = (step.get("with") or {}).get("sparse-checkout")
                if is_checkout(step) and sparse and retries(step) is None:
                    found.append((path.name, job, i))
    return found


class TestSparseCheckoutRetries:
    """A sparse checkout gets three tries, each with a short timeout."""

    @pytest.mark.parametrize(("workflow", "job", "index"), sparse_checkouts())
    def test_should_try_the_checkout_three_times(
        self, workflow: str, job: str, index: int
    ) -> None:
        steps = yaml.safe_load((WORKFLOWS / workflow).read_text())["jobs"][job]["steps"]
        tries = steps[index : index + TRIES]
        assert len(tries) == TRIES
        first = tries[0]
        assert first.get("timeout-minutes", 0) >= 1
        for n, step in enumerate(tries):
            assert is_checkout(step)
            assert step["uses"] == first["uses"]
            assert step["with"] == first["with"]
            assert step.get("timeout-minutes") == first["timeout-minutes"]
            if n < TRIES - 1:
                assert step.get("continue-on-error") is True
            if n > 0:
                assert retries(step) == tries[n - 1]["id"]
                theirs = conditions(step) - {
                    f"steps.{tries[n - 1]['id']}.outcome == 'failure'"
                }
                assert theirs == {t for t in conditions(first) if STATUS.search(t)}


def gate_workflows() -> list[str]:
    """Finds ci.yaml, codeql.yaml, check.classify.yaml, and each workflow that they
    call, directly or through another."""
    found = ["ci.yaml", "codeql.yaml", "check.classify.yaml"]
    for name in found:
        workflow = yaml.safe_load((WORKFLOWS / name).read_text())
        for spec in workflow["jobs"].values():
            uses = str(spec.get("uses", ""))
            called = uses.removeprefix("./.github/workflows/")
            if called != uses and called not in found:
                found.append(called)
    return found


def jobs_with_full_checkouts() -> list[tuple[str, str]]:
    found = []
    for name in gate_workflows():
        workflow = yaml.safe_load((WORKFLOWS / name).read_text())
        for job, spec in workflow["jobs"].items():
            if any(
                is_checkout(step)
                and not (step.get("with") or {}).get("sparse-checkout")
                for step in spec.get("steps") or []
            ):
                found.append((name, job))
    return found


class TestFullCheckoutTime:
    """Some runners get a slow connection to GitHub: a full checkout then takes up to 10
    minutes, and a new attempt on the same runner is slow too. The job needs the time to
    wait for it and still do its work."""

    @pytest.mark.parametrize(("workflow", "job"), jobs_with_full_checkouts())
    def test_should_leave_the_job_time_for_a_slow_checkout(
        self, workflow: str, job: str
    ) -> None:
        spec = yaml.safe_load((WORKFLOWS / workflow).read_text())["jobs"][job]
        limit = spec["timeout-minutes"]
        # An expression picks a limit from the inputs, so its smallest number counts.
        if isinstance(limit, str):
            limit = min(int(n) for n in re.findall(r"(?:&&|\|\|) (\d+)\b", limit))
        assert limit >= 20
