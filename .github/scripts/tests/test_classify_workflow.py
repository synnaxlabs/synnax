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
from pathlib import Path
from typing import Any

import pytest
import yaml

ROOT = Path(__file__).resolve().parents[3]
WORKFLOWS = ROOT / ".github" / "workflows"
CHECK = WORKFLOWS / "check.classify.yaml"
LABEL = WORKFLOWS / "label.classify.yaml"


def step(job: str, name: str, *, path: Path = CHECK) -> dict[str, Any]:
    workflow = yaml.safe_load(path.read_text())
    steps: list[dict[str, Any]] = workflow["jobs"][job]["steps"]
    (found,) = [s for s in steps if s.get("name") == name]
    return found


class TestClassifyWorkflow:
    def test_should_keep_the_surface_folder_in_each_artifact(self) -> None:
        """Should root each artifact at out/, since upload-artifact roots a list of
        exact paths at their common folder and drops the surface-<name> folder."""
        paths = step("surface", "Upload the result")["with"]["path"].split()
        assert paths == ["out/*/status", "out/*/diff"]

    def test_should_merge_the_artifacts_into_one_folder(self) -> None:
        """Should merge the artifacts, since a single matched artifact extracts
        without a folder of its own and the folders come from the artifacts."""
        download = step("merge", "Download the results")["with"]
        assert download["merge-multiple"] is True


class TestLabelWorkflow:
    @pytest.fixture
    def find(self, tmp_path: Path) -> Any:
        """Runs the steps that list the jobs and find the results of a run with the
        given jobs and artifacts, and returns the outputs."""
        gh = tmp_path / "bin" / "gh"
        gh.parent.mkdir()
        gh.write_text(
            "#!/bin/sh\n"
            'case "$*" in\n'
            f"*/artifacts*) cat {tmp_path}/artifacts ;;\n"
            f"*/jobs*) cat {tmp_path}/jobs ;;\n"
            "*) exit 1 ;;\n"
            "esac\n"
        )
        gh.chmod(0o755)
        output = tmp_path / "output"
        env = {
            **os.environ,
            "PATH": f"{gh.parent}:{os.environ['PATH']}",
            "GH_REPO": "synnaxlabs/synnax",
            "GITHUB_OUTPUT": str(output),
            "RUNNER_TEMP": str(tmp_path),
            "RUN_ID": "1",
        }

        def run(*, jobs: list[str], artifacts: list[str]) -> dict[str, str]:
            (tmp_path / "jobs").write_text("".join(f"{j}\n" for j in jobs))
            (tmp_path / "artifacts").write_text("".join(f"{a}\n" for a in artifacts))
            for name in ("List the jobs of the run", "Find the results"):
                script = step("label", name, path=LABEL)["run"]
                subprocess.run(
                    ["bash", "-e", "-c", script], cwd=ROOT, env=env, check=True
                )
            lines = output.read_text().splitlines()
            return dict(line.split("=", 1) for line in lines)

        return run

    @pytest.fixture
    def merge(self) -> str:
        """The title of the merge job."""
        title: str = yaml.safe_load(CHECK.read_text())["jobs"]["merge"]["name"]
        return title

    def test_should_read_each_artifact_of_a_run_with_no_merge_job(
        self, find: Any
    ) -> None:
        """Should read the surface artifacts of a release branch whose workflow
        predates the merge job, since it uploads no merged artifact."""
        found = find(
            jobs=["Compare core", "Compare oracle", "Relay the results"],
            artifacts=["surface-core", "surface-oracle"],
        )
        assert found == {"name": "", "split": "true"}
        name = "Download the results of a run with no merge job"
        download = step("label", name, path=LABEL)
        assert download["if"] == "steps.find.outputs.split == 'true'"
        assert download["with"]["pattern"] == "surface-*"
        assert "merge-multiple" not in download["with"]

    def test_should_find_the_merge_of_the_latest_attempt(
        self, find: Any, merge: str
    ) -> None:
        found = find(
            jobs=["Compare Oracle schemas", merge],
            artifacts=["surface-oracle", "surfaces-9", "surfaces-10"],
        )
        assert found == {"name": "surfaces-10"}

    def test_should_find_no_results_when_the_merge_failed(
        self, find: Any, merge: str
    ) -> None:
        """Should leave the results empty, so the classifier marks each surface as an
        error."""
        found = find(
            jobs=["Compare Oracle schemas", merge], artifacts=["surface-oracle"]
        )
        assert found == {"name": ""}
