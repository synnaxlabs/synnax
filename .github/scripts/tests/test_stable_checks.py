#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
import sys
from pathlib import Path
from typing import Any

import pytest
import yaml

from stable_checks import STEPS, Check, failed, passed

SCRIPTS = Path(__file__).parents[1]
WORKFLOWS = SCRIPTS.parent / "workflows"
LINT = Check("Core / Lint (linux, 2/6)", "Lint")
RUNNING: dict[str, Any] = {"status": "in_progress", "conclusion": None}
CANCELLED: dict[str, Any] = {"status": "completed", "conclusion": "cancelled"}
PASSED: dict[str, Any] = {"status": "completed", "conclusion": "success"}


def job(
    name: str, conclusion: str | None, *steps: tuple[str, str | None]
) -> dict[str, Any]:
    return {
        "name": name,
        "conclusion": conclusion,
        "steps": [{"name": n, "conclusion": c} for n, c in steps],
    }


def ci_steps(file: str = "ci.yaml") -> dict[str, set[str]]:
    """Returns the step names of each workflow that file calls, and of file."""
    names: set[str] = set()
    out = {file: names}
    for j in yaml.safe_load((WORKFLOWS / file).read_text())["jobs"].values():
        names.update(s["name"] for s in j.get("steps", []) if "name" in s)
        if j.get("uses", "").startswith("./"):
            for called, steps in ci_steps(Path(j["uses"]).name).items():
                out.setdefault(called, set()).update(steps)
    return out


class TestSteps:
    """Tests the list of checks against the workflows of CI."""

    def test_should_list_each_check_under_every_workflow_that_has_its_step(
        self,
    ) -> None:
        """A renamed step fails here, and so does a check with a listed name in a
        workflow that does not list it."""
        listed = {name for names in STEPS.values() for name in names}
        found = {file: names & listed for file, names in ci_steps().items()}
        assert {f: names for f, names in found.items() if names} == {
            file: set(names) for file, names in STEPS.items()
        }

    @pytest.mark.parametrize(
        ("tool", "install"), [("uv run", "uv sync"), ("cargo clippy", "cargo fetch")]
    )
    def test_should_install_the_tools_of_a_check_in_an_earlier_step(
        self, tool: str, install: str
    ) -> None:
        """A network fault in the install then keeps the rerun."""
        checked = 0
        for file, names in STEPS.items():
            jobs = yaml.safe_load((WORKFLOWS / file).read_text())["jobs"]
            for name, j in jobs.items():
                installed = False
                for step in j.get("steps", []):
                    run = step.get("run", "")
                    installed |= install in run
                    if step.get("name") in names and tool in run:
                        checked += 1
                        assert installed, f"{file}: {name}: {step['name']}"
        assert checked


class TestFailed:
    """Tests which failures a rerun cannot fix."""

    def test_should_return_a_failed_check(self) -> None:
        jobs = [
            job("A", "success", ("Lint", "success")),
            job("B", "failure", ("Set up Go", "success"), ("Lint", "failure")),
        ]
        assert failed(jobs) == [Check("B", "Lint")]

    @pytest.mark.parametrize(
        "other",
        [
            pytest.param(job("A", "failure", ("Test", "failure")), id="test"),
            pytest.param(
                job("A", "failure", ("Set up Go", "failure"), ("Lint", "skipped")),
                id="setup step",
            ),
            pytest.param(
                job("A", "failure", ("Test", "failure"), ("Lint", "failure")),
                id="check after another failure",
            ),
            pytest.param(
                job("A", "failure", ("Set up job", "success"), ("Lint", None)),
                id="lost runner",
            ),
            pytest.param(job("A", "timed_out", ("Lint", "failure")), id="timeout"),
            pytest.param(job("A", "cancelled", ("Lint", "cancelled")), id="cancel"),
        ],
    )
    def test_should_leave_other_failures_to_a_rerun(
        self, other: dict[str, Any]
    ) -> None:
        assert failed([other]) == []


class TestPassed:
    """Tests the result of a check in another run."""

    @pytest.mark.parametrize(
        ("run", "jobs", "expected"),
        [
            pytest.param(
                RUNNING,
                [
                    job("Core / Lint (linux, 1/6)", "success", ("Lint", "success")),
                    job("Core / Lint (linux, 2/6)", None, ("Lint", "success")),
                ],
                True,
                id="every shard passed the step",
            ),
            pytest.param(
                RUNNING,
                [
                    job("Core / Lint (linux, 1/6)", "failure", ("Lint", "failure")),
                    job("Core / Lint (linux, 2/6)", "success", ("Lint", "success")),
                ],
                False,
                id="another shard failed",
            ),
            pytest.param(
                RUNNING,
                [
                    job("Core / Lint (linux, 1/6)", None, ("Lint", "skipped")),
                    job("Core / Lint (linux, 2/6)", "success", ("Lint", "success")),
                    job("Core / Lint (linux, 3/6)", "success", ("Lint", "skipped")),
                    job("Core / Test (linux)", "failure", ("Test", "failure")),
                ],
                True,
                id="another shard has no such check",
            ),
            pytest.param(
                RUNNING,
                [job("Core / Lint (linux, 2/6)", None, ("Lint", None))],
                False,
                id="the step runs",
            ),
            pytest.param(
                RUNNING, [job("Core / Lint (linux, 2/6)", None)], False, id="queued"
            ),
            pytest.param(RUNNING, [], False, id="not created yet"),
            pytest.param(
                RUNNING, [job("Core", "skipped")], None, id="the call was skipped"
            ),
            pytest.param(
                CANCELLED,
                [job("Core", "skipped")],
                False,
                id="a cancelled run skipped the call",
            ),
            pytest.param(PASSED, [], None, id="the run passed without the job"),
            pytest.param(
                RUNNING,
                [
                    job(
                        "Core / Lint (linux, 2/6)",
                        "failure",
                        ("Set up Go", "failure"),
                        ("Lint", "skipped"),
                    )
                ],
                False,
                id="the job failed before the step",
            ),
        ],
    )
    def test_should_read_the_result(
        self, run: dict[str, Any], jobs: list[dict[str, Any]], expected: bool | None
    ) -> None:
        assert passed(LINT, run, jobs) is expected


@pytest.mark.parametrize("script", ["rerun_merge_group", "pull_unmergeable"])
def test_should_load_in_the_isolated_mode_of_the_workflows(script: str) -> None:
    path = str(SCRIPTS / f"{script}.py")
    code = f"import runpy; runpy.run_path({path!r})"
    subprocess.run([sys.executable, "-I", "-c", code], check=True, capture_output=True)
