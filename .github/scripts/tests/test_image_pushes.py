#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path
from typing import Any

import pytest
import yaml

WORKFLOWS = Path(__file__).resolve().parents[2] / "workflows"
ACTION = "docker/build-push-action@"
TRIES = 3


def is_push(step: dict[str, Any]) -> bool:
    return (
        str(step.get("uses", "")).startswith(ACTION)
        and step["with"].get("push", False) is not False
    )


def retried(step: dict[str, Any]) -> bool:
    return ".outcome == 'failure'" in str(step.get("if", ""))


def steps(workflow: str, job: str) -> list[dict[str, Any]]:
    found = yaml.safe_load((WORKFLOWS / workflow).read_text())["jobs"][job]["steps"]
    return list(found)


def pushes() -> list[tuple[str, str, int]]:
    """Finds the first try of each image push."""
    return [
        (path.name, job, i)
        for path in sorted(WORKFLOWS.glob("*.yaml"))
        for job, spec in (yaml.safe_load(path.read_text()).get("jobs") or {}).items()
        for i, step in enumerate(spec.get("steps") or [])
        if is_push(step) and not retried(step)
    ]


class TestImagePushes:
    """An image push gets three tries, and no try builds the image."""

    def test_should_find_the_pushes(self) -> None:
        assert {workflow for workflow, _, _ in pushes()} == {
            "build.docker.yaml",
            "build.synnax.yaml",
        }

    @pytest.mark.parametrize(("workflow", "job", "index"), pushes())
    def test_should_try_the_push_three_times(
        self, workflow: str, job: str, index: int
    ) -> None:
        tries = steps(workflow, job)[index : index + TRIES]
        first = tries[0]
        assert len(tries) == TRIES
        for n, step in enumerate(tries):
            assert step["uses"] == first["uses"]
            assert step["with"] == first["with"]
            assert step["timeout-minutes"] == first["timeout-minutes"]
            assert step.get("continue-on-error", False) is (n < TRIES - 1)
            if n > 0:
                assert step["if"] == f"steps.{tries[n - 1]['id']}.outcome == 'failure'"

    @pytest.mark.parametrize(("workflow", "job", "index"), pushes())
    def test_should_build_the_same_image_first_and_fail_on_a_build_error(
        self, workflow: str, job: str, index: int
    ) -> None:
        build, push = steps(workflow, job)[index - 1 : index + 1]
        assert build["uses"] == push["uses"]
        assert "continue-on-error" not in build
        assert "push" not in build["with"]
        assert "type=cacheonly" in build["with"]["outputs"]
        # Another value of one of these would build the image again in the push.
        for key in (
            "context",
            "file",
            "platforms",
            "build-args",
            "build-contexts",
            "cache-from",
        ):
            assert build["with"].get(key) == push["with"].get(key), key
