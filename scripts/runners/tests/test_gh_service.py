#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from dataclasses import dataclass
from pathlib import Path
from types import ModuleType

import pytest

import gh_disable
import gh_enable
from conftest import Fleet, instance
from registry import RunnerRegistry

RUNNER = "ubuntu-build-bot-i-0f44"


@dataclass(frozen=True)
class Command:
    """A command that sends a runner service action to an instance."""

    module: ModuleType
    action: str
    """The action that the sent line names, such as "stop"."""
    verb: str
    """The verb of the line for an instance that is not running."""


COMMANDS = [
    pytest.param(Command(gh_disable, "stop", "disable"), id="disable"),
    pytest.param(Command(gh_enable, "start", "enable"), id="enable"),
]


@pytest.mark.parametrize("cmd", COMMANDS)
class TestRun:
    """Tests for the commands that stop and start the runner service."""

    @pytest.mark.parametrize(
        ("windows", "document"),
        [(False, "AWS-RunShellScript"), (True, "AWS-RunPowerShellScript")],
        ids=["linux", "windows"],
    )
    def test_should_send_the_action_for_the_os_of_the_instance(
        self, cmd: Command, windows: bool, document: str
    ) -> None:
        aws = Fleet({"i-0f44aa": instance("running", windows=windows)})
        line = cmd.module.run(RUNNER, aws=aws, known=set())
        assert line == f"runner {cmd.action} sent to i-0f44aa (command-1)"
        commands = cmd.module.WINDOWS if windows else cmd.module.LINUX
        params = {
            "InstanceIds": ["i-0f44aa"],
            "DocumentName": document,
            "Parameters": {"commands": commands},
        }
        assert aws.calls == [("send_command", "us-east-2", params)]

    def test_should_send_nothing_to_an_instance_that_is_not_running(
        self, cmd: Command
    ) -> None:
        aws = Fleet({"i-0f44aa": instance("stopped")})
        line = cmd.module.run(RUNNER, aws=aws, known=set())
        assert line == f"i-0f44aa is stopped, nothing to {cmd.verb}"
        assert aws.calls == []


@pytest.mark.parametrize("cmd", COMMANDS)
class TestMain:
    """Tests for the command lines."""

    def test_should_pass_over_an_instance_that_a_registered_runner_claims(
        self,
        cmd: Command,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        registry = RunnerRegistry(tmp_path / "registry.json")
        registry.add({RUNNER: set(), f"{RUNNER}bb": set()}, found={})
        aws = Fleet({"i-0f44aa": instance("running"), "i-0f44bb": instance("running")})
        monkeypatch.setattr("sys.argv", [f"gh_{cmd.verb}.py", RUNNER])
        cmd.module.main(create_aws=lambda: aws, registry=registry.path)
        assert [params["InstanceIds"] for _, _, params in aws.calls] == [["i-0f44aa"]]
        out = capsys.readouterr().out
        assert out == f"runner {cmd.action} sent to i-0f44aa (command-1)\n"
