#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

import pytest

import ec2_on
from conftest import Fleet, instance
from registry import RunnerRegistry

RUNNER = "ubuntu-build-bot-i-0f44"


class TestMain:
    """Tests for the command line."""

    def test_should_pass_over_an_instance_that_a_registered_runner_claims(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        registry = RunnerRegistry(tmp_path / "registry.json")
        registry.add({RUNNER: set(), f"{RUNNER}bb": set()}, found={})
        aws = Fleet({"i-0f44aa": instance("stopped"), "i-0f44bb": instance("stopped")})
        monkeypatch.setattr("sys.argv", ["ec2_on.py", RUNNER])
        ec2_on.main(create_aws=lambda: aws, registry=registry.path)
        params = {"InstanceIds": ["i-0f44aa"]}
        assert aws.calls == [("start_instances", "us-east-2", params)]
