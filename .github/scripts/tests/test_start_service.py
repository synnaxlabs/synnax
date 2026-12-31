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

GITHUB = Path(__file__).resolve().parents[2]
ACTION = GITHUB / "actions/start-service/action.yaml"
TAG = "ghcr.io/synnaxlabs/synnax:src-0123"
PINNED = f"{TAG}@sha256:abcd"
DOCKER = """#!/usr/bin/env bash
[ "$1" = login ] && exit 0
echo "$*" >> "$CALLS"
[ "$(wc -l < "$CALLS")" -gt "$FAILURES" ]
"""


def pull_step() -> dict[str, Any]:
    steps = yaml.safe_load(ACTION.read_text())["runs"]["steps"]
    return next(step for step in steps if step.get("id") == "pull")


class Runner:
    """Runs the pull step with a docker that fails its first pulls."""

    def __init__(self, folder: Path) -> None:
        self.folder = folder
        for name, text in (("docker", DOCKER), ("sleep", "#!/bin/sh\n")):
            (folder / name).write_text(text)
            (folder / name).chmod(0o755)
        self.calls = folder / "calls"
        self.output = folder / "output"

    def run(self, image: str, failures: int = 0) -> int:
        self.calls.write_text("")
        self.output.write_text("")
        env = {
            "PATH": f"{self.folder}{os.pathsep}{os.environ['PATH']}",
            "CALLS": str(self.calls),
            "FAILURES": str(failures),
            "GITHUB_ACTOR": "actor",
            "GITHUB_OUTPUT": str(self.output),
            "IMAGE": image,
            "TOKEN": "token",
        }
        return subprocess.run(
            ["bash", "-e", "-o", "pipefail", "-c", pull_step()["run"]],
            env=env,
            check=False,
            capture_output=True,
        ).returncode

    @property
    def pulls(self) -> list[str]:
        return self.calls.read_text().splitlines()

    @property
    def outputs(self) -> dict[str, str]:
        lines = self.output.read_text().splitlines()
        return dict(line.split("=", 1) for line in lines)


@pytest.fixture
def runner(tmp_path: Path) -> Runner:
    return Runner(tmp_path)


class TestPull:
    """The step that gets the image from the registry or names its artifact."""

    def test_should_use_the_registry_when_it_has_the_image(
        self, runner: Runner
    ) -> None:
        assert runner.run(PINNED) == 0
        assert runner.pulls == [f"pull --quiet {PINNED}"]
        assert runner.outputs == {"image": PINNED}

    def test_should_try_again_after_a_failed_pull(self, runner: Runner) -> None:
        assert runner.run(PINNED, failures=2) == 0
        assert len(runner.pulls) == 3
        assert runner.outputs == {"image": PINNED}

    def test_should_name_the_artifact_when_every_pull_fails(
        self, runner: Runner
    ) -> None:
        assert runner.run(PINNED, failures=3) == 0
        assert len(runner.pulls) == 3
        assert runner.outputs == {"image": TAG, "artifact": "image-src-0123"}

    def test_should_not_pull_an_image_of_a_fork(self, runner: Runner) -> None:
        assert runner.run(TAG) == 0
        assert runner.pulls == []
        assert runner.outputs == {"image": TAG, "artifact": "image-src-0123"}

    def test_should_fail_when_no_tag_names_an_artifact(self, runner: Runner) -> None:
        image = "ghcr.io/synnaxlabs/synnax@sha256:abcd"
        assert runner.run(image, failures=3) == 1
        assert runner.outputs == {}


class TestArtifacts:
    """The images that the action starts have an artifact."""

    def test_should_keep_an_artifact_of_each_image_that_tests_start(self) -> None:
        found = {
            (path.name, name): job["with"].get("artifact", False)
            for path in sorted((GITHUB / "workflows").glob("*.yaml"))
            for name, job in (
                yaml.safe_load(path.read_text()).get("jobs") or {}
            ).items()
            if str(job.get("uses", "")).endswith("/build.docker.yaml")
        }
        assert found == {
            ("build.synnax.yaml", "driver-image"): False,
            ("ci.yaml", "core-image"): True,
            ("ci.yaml", "freighter-image"): True,
            ("test.console.repeat.yaml", "core-image"): True,
            ("warm.go.yaml", "core-image"): False,
        }
