#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import tomllib
from pathlib import Path
from typing import Any

import pytest
import yaml

ROOT = Path(__file__).resolve().parents[3]
CONFIG = ".github/buildkitd.toml"


def builders() -> list[tuple[str, dict[str, Any]]]:
    """Finds each step that sets up a Buildx builder, with its workflow or action."""
    github = ROOT / ".github"
    found = []
    for path in sorted([*github.glob("workflows/*.yaml"), *github.glob("actions/*/*")]):
        if path.suffix not in (".yaml", ".yml"):
            continue
        spec = yaml.safe_load(path.read_text())
        for job in [*(spec.get("jobs") or {}).values(), spec.get("runs") or {}]:
            found += [
                (path.name, step)
                for step in job.get("steps") or []
                if str(step.get("uses", "")).startswith("docker/setup-buildx-action@")
            ]
    return found


class TestBuildx:
    """A failed answer from Docker Hub does not fail an image build."""

    def test_should_find_the_builders(self) -> None:
        assert {"build.docker.yaml", "build.synnax.yaml", "preview.yaml"} <= {
            name for name, _ in builders()
        }

    @pytest.mark.parametrize(("name", "step"), builders())
    def test_should_give_each_builder_the_mirror(
        self, name: str, step: dict[str, Any]
    ) -> None:
        assert (step.get("with") or {}).get("buildkitd-config") == CONFIG, name

    def test_should_mirror_docker_hub(self) -> None:
        config = tomllib.loads((ROOT / CONFIG).read_text())
        assert config["registry"]["docker.io"]["mirrors"] == ["mirror.gcr.io"]
