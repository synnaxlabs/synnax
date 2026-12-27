#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path

import pytest
from scripts_common import stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "push_preview_images.sh"

REGISTRY = "123.dkr.ecr.us-east-1.amazonaws.com"
SHA = "a" * 40
IMAGE = f"{REGISTRY}/synnax-preview:pr-12-{SHA}-99-2"
COMMIT = "b" * 40

# Logs each call, and fails a load while the file "load_fails" exists. The file
# "push_fails" holds the number of pushes that fail before one passes.
FAKE_DOCKER = """#!/usr/bin/env bash
echo "docker $*" >> "$FAKE_DIR/calls"
if [[ $1 == load && -f "$FAKE_DIR/load_fails" ]]; then exit 1; fi
if [[ $1 == push && -f "$FAKE_DIR/push_fails" ]]; then
    left=$(< "$FAKE_DIR/push_fails")
    if ((left > 0)); then
        echo $((left - 1)) > "$FAKE_DIR/push_fails"
        exit 1
    fi
fi
"""


class Runner:
    """A fake deploy runner with Docker on PATH."""

    def __init__(self, path: Path) -> None:
        self.path = path
        bin_dir = write_stubs(
            path / "bin", {"docker": FAKE_DOCKER, "sleep": "#!/bin/sh\n"}
        )
        (path / "calls").touch()
        self.output = path / "output"
        self.output.touch()
        self.env = stub_env(
            bin_dir,
            FAKE_DIR=str(path),
            GITHUB_OUTPUT=str(self.output),
            REGISTRY=REGISTRY,
            IMAGES=str(path / "images"),
            PR="12",
            SHA=SHA,
            GITHUB_RUN_ID="99",
            GITHUB_RUN_ATTEMPT="2",
        )

    def run(self, **env: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT)],
            env={**self.env, **env},
            capture_output=True,
            text=True,
        )

    def calls(self) -> list[str]:
        return (self.path / "calls").read_text().splitlines()

    def pushes(self) -> list[str]:
        return [c for c in self.calls() if c.startswith("docker push")]

    def outputs(self) -> dict[str, str]:
        lines = self.output.read_text().splitlines()
        return dict(ln.split("=", 1) for ln in lines)


@pytest.fixture
def runner(tmp_path: Path) -> Runner:
    return Runner(tmp_path)


class TestPushPreviewImages:
    """Tests for pushing the images of a preview from the build job's archives."""

    def test_should_push_the_core_and_sample_images(self, runner: Runner) -> None:
        result = runner.run()
        assert result.returncode == 0, result.stderr
        images = runner.env["IMAGES"]
        assert runner.calls() == [
            f"docker load --quiet --input {images}/core.tar",
            f"docker tag synnax-preview:core {IMAGE}",
            f"docker load --quiet --input {images}/sample.tar",
            f"docker tag synnax-preview:sample {IMAGE}-sample",
            f"docker push --quiet {IMAGE}",
            f"docker push --quiet {IMAGE}-sample",
        ]
        assert runner.outputs() == {
            "image": IMAGE,
            "note": "",
            "devices": "false",
            "driver_note": "",
        }

    def test_should_note_the_commit_of_a_core_image_of_main(
        self, runner: Runner
    ) -> None:
        result = runner.run(COMMIT=COMMIT)
        assert result.returncode == 0, result.stderr
        assert runner.pushes() == [
            f"docker push --quiet {IMAGE}",
            f"docker push --quiet {IMAGE}-sample",
        ]
        assert runner.outputs()["note"] == (
            "This pull request changes no Go code, so the Core comes from main at "
            f"{COMMIT}."
        )

    @pytest.mark.parametrize("commit", ["main", "b" * 39, f"{COMMIT};rm"])
    def test_should_reject_a_commit_in_another_form(
        self, runner: Runner, commit: str
    ) -> None:
        result = runner.run(COMMIT=commit)
        assert result.returncode != 0
        assert "Not a commit" in result.stderr
        assert runner.calls() == []

    def test_should_push_nothing_when_a_load_fails(self, runner: Runner) -> None:
        (runner.path / "load_fails").touch()
        assert runner.run().returncode != 0
        assert runner.pushes() == []

    def test_should_push_again_after_the_registry_fails(self, runner: Runner) -> None:
        (runner.path / "push_fails").write_text("2")
        result = runner.run()
        assert result.returncode == 0, result.stderr
        assert runner.pushes() == [
            *[f"docker push --quiet {IMAGE}"] * 3,
            f"docker push --quiet {IMAGE}-sample",
        ]
        assert runner.outputs()["image"] == IMAGE

    def test_should_fail_after_three_failed_pushes(self, runner: Runner) -> None:
        (runner.path / "push_fails").write_text("3")
        result = runner.run()
        assert result.returncode != 0
        assert f"Could not push {IMAGE} after 3 attempts" in result.stderr
        assert runner.pushes() == [f"docker push --quiet {IMAGE}"] * 3
        assert runner.outputs() == {}

    def test_should_push_the_devices_image_when_the_driver_was_found(
        self, runner: Runner
    ) -> None:
        note = (
            "The Driver comes from integration run 123, built from the Driver "
            "sources of this pull request."
        )
        result = runner.run(DRIVER_FOUND="true", DRIVER_NOTE=note)
        assert result.returncode == 0, result.stderr
        images = runner.env["IMAGES"]
        assert runner.calls()[-3:] == [
            f"docker load --quiet --input {images}/devices.tar",
            f"docker tag synnax-preview:devices {IMAGE}-devices",
            f"docker push --quiet {IMAGE}-devices",
        ]
        outputs = runner.outputs()
        assert outputs["devices"] == "true"
        assert outputs["driver_note"] == note

    @pytest.mark.parametrize(
        "note",
        [
            "The Driver comes from merge queue run 9, so it lacks the Driver "
            "changes of this pull request.",
            "No integration run has a live Driver, so this preview has none.",
        ],
    )
    def test_should_pass_on_each_note_of_the_driver(
        self, runner: Runner, note: str
    ) -> None:
        result = runner.run(DRIVER_FOUND="false", DRIVER_NOTE=note)
        assert result.returncode == 0, result.stderr
        assert runner.outputs()["devices"] == "false"
        assert runner.outputs()["driver_note"] == note

    @pytest.mark.parametrize("found", ["false", "yes", ""])
    def test_should_push_no_devices_image_unless_found_is_true(
        self, runner: Runner, found: str
    ) -> None:
        assert runner.run(DRIVER_FOUND=found).returncode == 0
        assert not any("synnax-preview:devices" in c for c in runner.calls())
        assert runner.outputs()["devices"] == "false"

    def test_should_reject_another_note_of_the_driver(self, runner: Runner) -> None:
        result = runner.run(DRIVER_NOTE="Visit https://example.com now.")
        assert result.returncode != 0
        assert "Not a note of the Driver" in result.stderr
        assert runner.calls() == []
