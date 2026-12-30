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

import gh_disable
from conftest import Fleet, instance
from registry import RunnerRegistry

RUNNER = "ubuntu-build-bot-i-0f44"


class TestRun:
    """Tests for the command that stops the runner service."""

    @pytest.mark.parametrize(
        ("windows", "document", "commands"),
        [
            (False, "AWS-RunShellScript", gh_disable.LINUX),
            (True, "AWS-RunPowerShellScript", gh_disable.WINDOWS),
        ],
        ids=["linux", "windows"],
    )
    def test_should_send_the_stop_for_the_os_of_the_instance(
        self, windows: bool, document: str, commands: list[str]
    ) -> None:
        aws = Fleet({"i-0f44aa": instance("running", windows=windows)})
        line = gh_disable.run(RUNNER, aws=aws, known=set())
        assert line == "runner stop sent to i-0f44aa (command-1)"
        params = {
            "InstanceIds": ["i-0f44aa"],
            "DocumentName": document,
            "Parameters": {"commands": commands},
        }
        assert aws.calls == [("send_command", "us-east-2", params)]

    def test_should_send_nothing_to_an_instance_that_is_not_running(self) -> None:
        aws = Fleet({"i-0f44aa": instance("stopped")})
        line = gh_disable.run(RUNNER, aws=aws, known=set())
        assert line == "i-0f44aa is stopped, nothing to disable"
        assert aws.calls == []


class TestMain:
    """Tests for the command line."""

    def test_should_pass_over_an_instance_that_a_registered_runner_claims(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        registry = RunnerRegistry(tmp_path / "registry.json")
        registry.add({RUNNER: set(), f"{RUNNER}bb": set()}, found={})
        aws = Fleet({"i-0f44aa": instance("running"), "i-0f44bb": instance("running")})
        monkeypatch.setattr("sys.argv", ["gh_disable.py", RUNNER])
        gh_disable.main(create_aws=lambda: aws, registry=registry.path)
        assert [params["InstanceIds"] for _, _, params in aws.calls] == [["i-0f44aa"]]
        out = capsys.readouterr().out
        assert out == "runner stop sent to i-0f44aa (command-1)\n"
