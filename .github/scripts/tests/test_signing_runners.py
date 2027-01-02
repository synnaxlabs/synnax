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

from fork_runners import is_hosted

SCRIPTS = Path(__file__).resolve().parents[1]
WORKFLOW = SCRIPTS.parent / "workflows" / "build.synnax.yaml"
JOBS: dict[str, dict[str, Any]] = yaml.safe_load(WORKFLOW.read_text())["jobs"]
SIGNING_SECRET = re.compile(r"secrets\.(APPLE|AZURE|KEYCHAIN)_")
SIGN_STEP = re.compile(r'\[windows\]="(Sign [^"]+)"')


def signing_jobs() -> list[str]:
    """Finds the jobs with steps that read a code signing secret."""
    return [
        name
        for name, job in JOBS.items()
        if "steps" in job and SIGNING_SECRET.search(yaml.safe_dump(job))
    ]


class TestSigningRunners:
    """The build bots also run pull request jobs, so no signing secret reaches one."""

    def test_should_sign_each_binary_in_a_job_of_its_own(self) -> None:
        assert signing_jobs() == [
            "sign-macos-driver",
            "sign-macos-core",
            "sign-windows-driver",
            "sign-windows-core",
        ]

    @pytest.mark.parametrize("name", signing_jobs())
    def test_should_sign_on_a_hosted_runner(self, name: str) -> None:
        assert is_hosted(JOBS[name]["runs-on"])

    @pytest.mark.parametrize("name", signing_jobs())
    def test_should_sign_before_the_release_statements(self, name: str) -> None:
        assert name in JOBS["sign-ed25519"]["needs"]
        assert name in JOBS["sign-ml-dsa"]["needs"]

    def test_should_name_the_step_that_the_artifact_cache_looks_for(self) -> None:
        text = (SCRIPTS / "check_artifact_cache.sh").read_text()
        match = SIGN_STEP.search(text)
        assert match is not None
        steps = JOBS["sign-windows-driver"]["steps"]
        assert match.group(1) in [step["name"] for step in steps]
