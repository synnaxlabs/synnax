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
ACTION = GITHUB / "actions/start-service"
TAG = "ghcr.io/synnaxlabs/synnax:src-0123"
PINNED = f"{TAG}@sha256:abcd"
ARTIFACT = "image-src-0123"
# Records each call but a login. The first FAILURES pulls fail.
DOCKER = """#!/usr/bin/env bash
[ "$1" = login ] && exit 0
echo "$*" >> "$CALLS"
[ "$1" != pull ] || [ "$(grep -c ^pull "$CALLS")" -gt "$FAILURES" ]
"""


def step(path: Path, name: str) -> dict[str, Any]:
    """Returns the step of an action, or of the only job of a workflow."""
    spec = yaml.safe_load(path.read_text())
    steps = spec["runs"]["steps"] if "runs" in spec else spec["jobs"]["build"]["steps"]
    return dict(next(s for s in steps if s["name"] == name))


class Runner:
    """Runs a step with a docker that fails its first pulls."""

    def __init__(self, folder: Path) -> None:
        self.folder = folder
        for name, text in (("docker", DOCKER), ("sleep", "#!/bin/sh\n")):
            (folder / name).write_text(text)
            (folder / name).chmod(0o755)
        self.calls = folder / "calls"
        self.output = folder / "output"

    def run(
        self, path: Path, name: str, failures: int = 0, **env: str
    ) -> subprocess.CompletedProcess[str]:
        self.calls.write_text("")
        self.output.write_text("")
        return subprocess.run(
            ["bash", "-e", "-o", "pipefail", "-c", step(path, name)["run"]],
            env={
                "PATH": f"{self.folder}{os.pathsep}{os.environ['PATH']}",
                "CALLS": str(self.calls),
                "FAILURES": str(failures),
                "GITHUB_ACTION_PATH": str(ACTION),
                "GITHUB_ACTOR": "actor",
                "GITHUB_OUTPUT": str(self.output),
                "RUNNER_TEMP": "/temp",
                "TOKEN": "token",
                **env,
            },
            check=False,
            capture_output=True,
            text=True,
        )

    @property
    def docker(self) -> list[str]:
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

    path = ACTION / "action.yaml"
    name = "Pull the image"

    def test_should_use_the_registry_when_it_has_the_image(
        self, runner: Runner
    ) -> None:
        assert runner.run(self.path, self.name, IMAGE=PINNED).returncode == 0
        assert runner.docker == [f"pull --quiet {PINNED}"]
        assert runner.outputs == {"image": PINNED}

    def test_should_try_again_after_a_failed_pull(self, runner: Runner) -> None:
        assert runner.run(self.path, self.name, 2, IMAGE=PINNED).returncode == 0
        assert len(runner.docker) == 3
        assert runner.outputs == {"image": PINNED}

    def test_should_name_the_artifact_when_every_pull_fails(
        self, runner: Runner
    ) -> None:
        assert runner.run(self.path, self.name, 3, IMAGE=PINNED).returncode == 0
        assert len(runner.docker) == 3
        assert runner.outputs == {"image": TAG, "artifact": ARTIFACT}

    def test_should_not_pull_an_image_of_a_fork(self, runner: Runner) -> None:
        assert runner.run(self.path, self.name, IMAGE=TAG).returncode == 0
        assert runner.docker == []
        assert runner.outputs == {"image": TAG, "artifact": ARTIFACT}

    def test_should_fail_when_no_tag_names_an_artifact(self, runner: Runner) -> None:
        image = "ghcr.io/synnaxlabs/synnax@sha256:abcd"
        assert runner.run(self.path, self.name, 3, IMAGE=image).returncode == 1
        assert runner.outputs == {}


class TestLoad:
    """The step that loads the artifact, or goes back to the registry without one."""

    def load(
        self, runner: Runner, download: str, failures: int = 0, image: str = PINNED
    ) -> subprocess.CompletedProcess[str]:
        return runner.run(
            ACTION / "action.yaml",
            "Load the image",
            failures,
            ARTIFACT=ARTIFACT,
            DOWNLOAD=download,
            IMAGE=image,
            LOADED=TAG,
        )

    def test_should_load_the_artifact(self, runner: Runner) -> None:
        assert self.load(runner, "success").returncode == 0
        assert runner.docker == [f"load --input /temp/{ARTIFACT}/image.tar"]
        assert runner.outputs == {"image": TAG}

    def test_should_pull_again_when_the_run_has_no_artifact(
        self, runner: Runner
    ) -> None:
        assert self.load(runner, "failure", 3).returncode == 0
        assert runner.docker == [f"pull --quiet {PINNED}"] * 4
        assert runner.outputs == {"image": PINNED}

    def test_should_name_both_sources_when_both_fail(self, runner: Runner) -> None:
        result = self.load(runner, "failure", 4)
        assert result.returncode == 1
        assert "from the registry or from image-src-0123" in result.stdout
        assert runner.outputs == {}

    def test_should_not_pull_an_image_of_a_fork(self, runner: Runner) -> None:
        assert self.load(runner, "failure", image=TAG).returncode == 1
        assert runner.docker == []


class TestBuild:
    """The steps of Build - Docker that keep the image as an artifact."""

    path = GITHUB / "workflows/build.docker.yaml"

    def check(self, runner: Runner, artifact: str, failures: int = 0) -> int:
        return runner.run(
            self.path, "Check for the image", failures, IMAGE=TAG, ARTIFACT=artifact
        ).returncode

    def test_should_save_an_image_that_an_earlier_run_built(
        self, runner: Runner
    ) -> None:
        assert self.check(runner, "true", 2) == 0
        assert runner.docker[-1] == f"save --output /temp/image.tar {TAG}"
        assert runner.outputs == {"found": "true"}

    def test_should_build_an_image_that_it_cannot_pull(self, runner: Runner) -> None:
        assert self.check(runner, "true", 3) == 0
        assert runner.outputs == {}

    def test_should_not_pull_an_image_with_no_artifact(self, runner: Runner) -> None:
        assert self.check(runner, "false") == 0
        assert runner.docker == [f"manifest inspect {TAG}"]
        assert runner.outputs == {"found": "true"}

    @pytest.mark.parametrize(
        ("artifact", "fork", "image"),
        [
            ("true", "false", PINNED),
            ("false", "false", "ghcr.io/synnaxlabs/synnax@sha256:abcd"),
            ("true", "true", TAG),
        ],
    )
    def test_should_keep_the_tag_that_names_the_artifact(
        self, runner: Runner, artifact: str, fork: str, image: str
    ) -> None:
        result = runner.run(
            self.path,
            "Resolve the digest",
            IMAGE=TAG,
            ARTIFACT=artifact,
            DIGEST="sha256:abcd",
            FORK=fork,
        )
        assert result.returncode == 0
        assert runner.outputs == {"image": image}

    def test_should_keep_an_artifact_of_each_image_that_tests_start(self) -> None:
        found = {}
        for path in sorted((GITHUB / "workflows").glob("*.yaml")):
            jobs = yaml.safe_load(path.read_text()).get("jobs") or {}
            for name, job in jobs.items():
                if str(job.get("uses", "")).endswith("/build.docker.yaml"):
                    found[path.name, name] = job["with"].get("artifact", False)
        assert found == {
            ("build.synnax.yaml", "driver-image"): False,
            ("ci.yaml", "core-image"): True,
            ("ci.yaml", "freighter-image"): True,
            ("test.console.repeat.yaml", "core-image"): True,
            ("warm.go.yaml", "core-image"): False,
        }
