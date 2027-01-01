#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import base64
import os
import subprocess
import sys
from pathlib import Path
from urllib.request import Request

import pytest
import synnax as sy
from botocore.exceptions import ClientError
from mypy_boto3_ssm.literals import CommandInvocationStatusType
from mypy_boto3_ssm.type_defs import CommandPluginTypeDef

import agent_deploy
import conftest
from agent_deploy import (
    POLL,
    STOP_LINUX,
    STOP_WINDOWS,
    Invocations,
    check_names,
    install_commands,
    public_hostname,
    run,
    scaler_paused,
)
from scaler import SCALER_CMD

# No test waits out a sleep of the script.
pytestmark = pytest.mark.usefixtures("sleeps")

COMMIT = "a" * 40
UBUNTU = "i-0aaa"
WINDOWS = "i-0bbb"
CACHE = "i-0ddd"
LINUX_COMMANDS = ["linux"]
WINDOWS_COMMANDS = ["windows"]


def instance(
    name: str,
    *,
    windows: bool = False,
    state: str = "running",
    runner: bool = True,
    agent: str | None = None,
    spot: bool = False,
) -> dict:
    tags = {"Name": name}
    if runner:
        tags["RunnerOS"] = "windows" if windows else "ubuntu"
    if agent is not None:
        tags["RunnerAgent"] = agent
    return {
        "region": "us-east-2",
        "state": state,
        "running": state == "running",
        "windows": windows,
        "spot": spot,
        "tags": tags,
    }


class Fleet:
    """Stands in for AWS: holds the instances, records the commands each one gets, and
    answers the statuses queued for an instance, the last one for good. A status of None
    is a command that SSM does not list yet. A started instance runs at the next look,
    and SSM rejects an instance for the number of sends in rejections. An instance in
    refusals does not start, and raises its error."""

    def __init__(self, **instances: dict) -> None:
        self.found = {i.replace("_", "-"): info for i, info in instances.items()}
        self.sent: dict[str, list[str]] = {}
        self.statuses: dict[str, list[CommandInvocationStatusType | None]] = {}
        self.outputs: dict[str, str] = {}
        self.rejections: dict[str, int] = {}
        self.started: list[str] = []
        self.refusals: dict[str, Exception] = {}
        self.ssm = {"us-east-2": self}
        self.ec2 = {"us-east-2": self}

    def instances(self) -> dict[str, dict]:
        for info in self.found.values():
            if info["state"] == "pending":
                info.update(state="running", running=True)
        return self.found

    def start_instances(self, *, InstanceIds: list[str]) -> None:
        for iid in InstanceIds:
            if iid in self.refusals:
                raise self.refusals[iid]
        self.started.extend(InstanceIds)
        for iid in InstanceIds:
            self.found[iid]["state"] = "pending"

    def run(self, iid: str, *, info: dict, linux: list[str], windows: list[str]) -> str:
        if self.rejections.get(iid):
            self.rejections[iid] -= 1
            raise ValueError("InvalidInstanceId")
        self.sent[iid] = windows if info["windows"] else linux
        return f"command-{iid}"

    def list_command_invocations(
        self, *, CommandId: str, InstanceId: str, Details: bool
    ) -> Invocations:
        assert CommandId == f"command-{InstanceId}"
        queue = self.statuses.get(InstanceId, ["Success"])
        status = queue.pop(0) if len(queue) > 1 else queue[0]
        if status is None:
            return {"CommandInvocations": []}
        plugins: list[CommandPluginTypeDef] = [
            {"Output": self.outputs.get(InstanceId, "")}
        ]
        return {"CommandInvocations": [{"Status": status, "CommandPlugins": plugins}]}


def send(
    fleet: Fleet, *, start_stopped: bool = False, usage_hosts: bool = False
) -> bool:
    return run(
        fleet,
        commands=lambda _: (LINUX_COMMANDS, WINDOWS_COMMANDS),
        start_stopped=start_stopped,
        usage_hosts=usage_hosts,
    )


def refusal(code: str) -> ClientError:
    return ClientError({"Error": {"Code": code}}, "StartInstances")


def cache(*, state: str = "running", agent: str = "bazel_cache") -> dict:
    return instance("bazel-cache-grpc", state=state, runner=False, agent=agent)


@pytest.fixture
def fleet() -> Fleet:
    return Fleet(
        i_0aaa=instance("ubuntu-build-new"),
        i_0bbb=instance("windows-build-new", windows=True),
    )


class TestRun:
    """Tests for running commands on the runners of the fleet."""

    def test_should_send_each_running_runner_the_commands_of_its_system(
        self,
        fleet: Fleet,
        sleeps: list[sy.TimeSpan],
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        assert send(fleet)
        assert fleet.sent == {UBUNTU: LINUX_COMMANDS, WINDOWS: WINDOWS_COMMANDS}
        assert capsys.readouterr().out == (
            "i-0aaa ubuntu-build-new: Success\ni-0bbb windows-build-new: Success\n"
        )

    def test_should_skip_an_instance_that_is_not_a_runner(self) -> None:
        fleet = Fleet(i_0ccc=instance("Sandbox-Windows", windows=True, runner=False))
        assert send(fleet, start_stopped=True)
        assert fleet.sent == {}

    def test_should_pass_over_a_host_with_no_runner(self, fleet: Fleet) -> None:
        fleet.found[CACHE] = cache()
        assert send(fleet)
        assert CACHE not in fleet.sent

    def test_should_send_a_host_with_no_runner_the_commands_when_asked(
        self, fleet: Fleet
    ) -> None:
        fleet.found[CACHE] = cache()
        assert send(fleet, usage_hosts=True)
        assert fleet.sent[CACHE] == LINUX_COMMANDS

    def test_should_pass_over_a_runner_that_is_not_running(
        self,
        fleet: Fleet,
        sleeps: list[sy.TimeSpan],
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        fleet.found[WINDOWS] = instance("windows-build-new", state="stopped")
        assert send(fleet)
        assert list(fleet.sent) == [UBUNTU]
        assert fleet.started == []
        assert "i-0bbb windows-build-new: stopped\n" in capsys.readouterr().out

    def test_should_wait_until_each_command_ends(
        self, fleet: Fleet, sleeps: list[sy.TimeSpan]
    ) -> None:
        fleet.statuses[UBUNTU] = [None, "Pending", "InProgress", "Success"]
        assert send(fleet)
        assert sleeps == [POLL, POLL, POLL, POLL]

    def test_should_fail_and_print_the_output_of_a_failed_command(
        self,
        fleet: Fleet,
        sleeps: list[sy.TimeSpan],
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        fleet.statuses[WINDOWS] = ["Failed"]
        fleet.outputs[WINDOWS] = "RunnerAgent did not stay up\n"
        assert not send(fleet)
        assert capsys.readouterr().out.endswith(
            "i-0bbb windows-build-new: Failed\nRunnerAgent did not stay up\n"
        )

    def test_should_send_again_until_ssm_takes_the_runner(
        self, fleet: Fleet, sleeps: list[sy.TimeSpan]
    ) -> None:
        fleet.rejections[UBUNTU] = 2
        assert send(fleet)
        assert fleet.sent[UBUNTU] == LINUX_COMMANDS

    def test_should_fail_a_runner_that_ssm_does_not_take_in_time(
        self,
        fleet: Fleet,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        monkeypatch.setattr(agent_deploy, "TIMEOUT", sy.TimeSpan(0))
        fleet.rejections[UBUNTU] = 1
        fleet.statuses[WINDOWS] = ["InProgress"]
        assert not send(fleet)
        out = capsys.readouterr().out
        assert "i-0aaa ubuntu-build-new: not sent, ValueError\n" in out
        assert "i-0bbb windows-build-new: InProgress\n" in out


class TestStart:
    """Tests for starting the stopped runners before an install."""

    def test_should_start_a_stopped_runner_and_send_it_the_commands(
        self,
        fleet: Fleet,
        sleeps: list[sy.TimeSpan],
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        fleet.found[WINDOWS] = instance(
            "windows-build-new", windows=True, state="stopped"
        )
        assert send(fleet, start_stopped=True)
        assert fleet.started == [WINDOWS]
        assert fleet.sent[WINDOWS] == WINDOWS_COMMANDS
        assert capsys.readouterr().out.endswith(
            "Started 1 runners. The scaler stops the idle ones.\n"
        )

    def test_should_start_a_runner_once_it_is_stopped(
        self, fleet: Fleet, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        fleet.found[UBUNTU] = instance("ubuntu-build-new", state="stopping")

        def sleep(span: sy.TimeSpan) -> None:
            if fleet.found[UBUNTU]["state"] == "stopping":
                fleet.found[UBUNTU]["state"] = "stopped"

        monkeypatch.setattr(sy, "sleep", sleep)
        assert send(fleet, start_stopped=True)
        assert fleet.started == [UBUNTU]

    def test_should_never_start_a_host_with_no_runner(
        self, fleet: Fleet, capsys: pytest.CaptureFixture[str]
    ) -> None:
        fleet.found[CACHE] = cache(state="stopped")
        assert send(fleet, start_stopped=True, usage_hosts=True)
        assert fleet.started == []
        assert CACHE not in fleet.sent
        assert "i-0ddd bazel-cache-grpc: stopped\n" in capsys.readouterr().out

    def test_should_skip_a_terminated_runner(
        self, fleet: Fleet, sleeps: list[sy.TimeSpan]
    ) -> None:
        fleet.found[UBUNTU] = instance("ubuntu-build-new", state="terminated")
        assert send(fleet, start_stopped=True)
        assert fleet.started == []
        assert list(fleet.sent) == [WINDOWS]

    @pytest.mark.parametrize("spot", [True, False])
    def test_should_skip_a_runner_with_no_capacity_and_warn(
        self, fleet: Fleet, capsys: pytest.CaptureFixture[str], spot: bool
    ) -> None:
        fleet.found[UBUNTU] = instance("ubuntu-build-new", state="stopped", spot=spot)
        fleet.refusals[UBUNTU] = refusal("InsufficientInstanceCapacity")
        assert send(fleet, start_stopped=True)
        assert list(fleet.sent) == [WINDOWS]
        out = capsys.readouterr().out
        assert (
            "i-0aaa ubuntu-build-new: not started, InsufficientInstanceCapacity\n"
        ) in out
        assert "\n::warning::AWS has no capacity to start i-0aaa. " in out
        assert "Started" not in out

    @pytest.mark.parametrize(
        ("spot", "error", "reason"),
        [
            (False, "UnauthorizedOperation", "UnauthorizedOperation"),
            (True, "UnauthorizedOperation", "UnauthorizedOperation"),
            (True, None, "RuntimeError"),
        ],
    )
    def test_should_fail_a_runner_that_does_not_start(
        self,
        fleet: Fleet,
        capsys: pytest.CaptureFixture[str],
        spot: bool,
        error: str | None,
        reason: str,
    ) -> None:
        fleet.found[UBUNTU] = instance("ubuntu-build-new", state="stopped", spot=spot)
        fleet.refusals[UBUNTU] = refusal(error) if error else RuntimeError("lost")
        assert not send(fleet, start_stopped=True)
        out = capsys.readouterr().out
        assert f"i-0aaa ubuntu-build-new: not started, {reason}\n" in out
        assert "::warning::" not in out

    def test_should_fail_a_runner_that_does_not_stop_in_time(
        self,
        fleet: Fleet,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        monkeypatch.setattr(agent_deploy, "TIMEOUT", sy.TimeSpan(0))
        fleet.found[UBUNTU] = instance("ubuntu-build-new", state="stopping")
        assert not send(fleet, start_stopped=True)
        assert "i-0aaa ubuntu-build-new: stopping\n" in capsys.readouterr().out


class TestInstallCommands:
    """Tests for the commands that install the agent on a runner."""

    def test_should_run_the_install_script_of_the_commit_on_each_system(self) -> None:
        linux, windows = install_commands(
            commit=COMMIT,
            host="203.0.113.7",
            ca="Y2E=",
            info=instance("ubuntu-build-new"),
        )
        source = f"https://raw.githubusercontent.com/synnaxlabs/synnax/{COMMIT}"
        assert linux == [
            f"curl -fsSL -o /tmp/agent_install.sh {source}/scripts/runners/"
            f"agent_install.sh && bash /tmp/agent_install.sh {COMMIT} 203.0.113.7 Y2E= "
            "ubuntu-build-bot self-hosted,linux,x64,ubuntu-build-bot"
        ]
        assert f"'{source}/scripts/runners/agent_install.ps1'" in windows[-1]
        assert f"-Commit '{COMMIT}' -CoreHost '203.0.113.7' -Ca 'Y2E='" in windows[-1]
        assert windows[-1].endswith("catch { Write-Output $_; exit 1 }")

    def test_should_install_the_agent_alone_on_a_host_with_no_runner(self) -> None:
        linux, windows = install_commands(
            commit=COMMIT, host="203.0.113.7", ca="Y2E=", info=cache()
        )
        assert linux[0].endswith(
            f"bash /tmp/agent_install.sh {COMMIT} 203.0.113.7 Y2E= "
            "--no-runner bazel_cache"
        )
        assert windows[-1].endswith("exit 1")

    def test_should_install_the_start_of_the_runner_pool(self) -> None:
        _, windows = install_commands(
            commit=COMMIT,
            host="203.0.113.7",
            ca="Y2E=",
            info=instance("windows-tester-new", windows=True),
        )
        assert (
            "-Prefix 'windows-tester' "
            "-Labels 'self-hosted,Windows,X64,windows-test-bot'"
        ) in windows[-1]

    def test_should_install_the_start_of_the_cpp_pool(self) -> None:
        linux, _ = install_commands(
            commit=COMMIT,
            host="203.0.113.7",
            ca="Y2E=",
            info=instance("ubuntu-cpp-new"),
        )
        assert linux[0].endswith("ubuntu-cpp-bot self-hosted,linux,x64,ubuntu-cpp-bot")

    def test_should_search_every_known_runner_folder(self) -> None:
        _, windows = install_commands(
            commit=COMMIT,
            host="203.0.113.7",
            ca="Y2E=",
            info=instance("windows-tester-new", windows=True),
        )
        assert (
            "-Runners 'C:\\actions-runner', "
            "'C:\\Users\\Administrator\\Desktop\\actions-runner' }"
        ) in windows[-1]


class TestStop:
    """Tests for the commands that stop the agent."""

    @pytest.mark.parametrize(
        ("show", "code", "stopped"),
        [
            ("echo loaded", 0, True),
            ("echo not-found", 0, False),
            # Neither the look nor the stop reaches systemd.
            ("exit 1", 1, True),
        ],
    )
    def test_should_stop_the_agent_unless_the_runner_has_none(
        self, tmp_path: Path, show: str, code: int, stopped: bool
    ) -> None:
        systemctl = tmp_path / "systemctl"
        systemctl.write_text(
            "#!/bin/sh\n"
            f'if [ "$1" = stop ]; then touch "{tmp_path}/stopped"; exit {code}; fi\n'
            f"{show}\n"
        )
        systemctl.chmod(0o755)
        result = subprocess.run(
            ["sh", "-c", "\n".join(STOP_LINUX)],
            env={"PATH": f"{tmp_path}:{os.environ['PATH']}"},
            check=False,
        )
        assert result.returncode == code
        assert (tmp_path / "stopped").exists() is stopped

    def test_should_fail_on_windows_when_it_cannot_list_the_processes(self) -> None:
        assert STOP_WINDOWS[0] == "$ErrorActionPreference = 'Stop'"
        listing = next(c for c in STOP_WINDOWS if "Win32_Process" in c)
        assert "-ErrorAction" not in listing.split("|")[0]


class TestCheckNames:
    """Tests for checking the names of the hosts with no runner."""

    def test_should_accept_a_name(self) -> None:
        check_names({CACHE: cache()})

    @pytest.mark.parametrize("name", ["", "bazel cache", "a;b"])
    def test_should_refuse_a_tag_value_that_is_not_a_name(self, name: str) -> None:
        with pytest.raises(ValueError, match="i-0ddd"):
            check_names({CACHE: cache(agent=name)})

    def test_should_pass_over_a_terminated_host(self) -> None:
        check_names({CACHE: cache(state="terminated", agent="")})


class TestPublicHostname:
    """Tests for reading the public DNS name of the box."""

    def test_should_ask_the_metadata_service_with_a_session_token(self) -> None:
        requests: list[Request] = []
        hostname = "ec2-203-0-113-7.compute-1.amazonaws.com"

        def fetch(request: Request) -> bytes:
            requests.append(request)
            if request.get_method() == "PUT":
                return b"token"
            return f"{hostname}\n".encode()

        assert public_hostname(fetch) == hostname
        token, name = requests
        assert token.full_url == "http://169.254.169.254/latest/api/token"
        assert token.get_header("X-aws-ec2-metadata-token-ttl-seconds") == "60"
        assert name.full_url.endswith("/meta-data/public-hostname")
        assert name.get_header("X-aws-ec2-metadata-token") == "token"


class Switch(conftest.Writer):
    def __init__(self, *, controller: "Controller", start: sy.TimeStamp) -> None:
        super().__init__(client=controller, start=start)
        self.controller = controller

    def write(self, frame: dict) -> None:
        super().write(frame)
        if not self.controller.deaf:
            self.controller.state = frame[SCALER_CMD]


class Controller(conftest.Client):
    """Stands in for the Core with the controller behind it: the scaler state follows
    each switch command unless deaf is set. A state of None is a controller that does
    not run."""

    def __init__(self, state: bool | None = True) -> None:
        super().__init__()
        self.state = state
        self.deaf = False
        self.closed = False

    def open_writer(
        self, start: sy.TimeStamp, *args: object, **kwargs: object
    ) -> Switch:
        return Switch(controller=self, start=start)

    def read(self, time_range: sy.TimeRange, name: str) -> list[bool]:
        return [] if self.state is None else [self.state]

    def close(self) -> None:
        self.closed = True


class TestScalerPaused:
    """Tests for keeping the scaler off during an install."""

    def test_should_turn_the_scaler_off_for_the_block_and_on_after(self) -> None:
        client = Controller()
        with scaler_paused(client):
            assert client.state is False
        assert client.written(SCALER_CMD) == [False, True]

    @pytest.mark.parametrize("state", [False, None])
    def test_should_leave_a_scaler_that_is_off_or_has_no_controller(
        self, state: bool | None
    ) -> None:
        client = Controller(state)
        with scaler_paused(client):
            pass
        assert client.written(SCALER_CMD) == []

    def test_should_say_that_a_scaler_that_was_off_stays_off(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        with scaler_paused(Controller(False)):
            pass
        assert "scaler was off before the deploy" in capsys.readouterr().out

    def test_should_say_nothing_about_a_scaler_that_was_on(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        with scaler_paused(Controller()):
            pass
        assert "scaler was off" not in capsys.readouterr().out

    def test_should_turn_the_scaler_on_again_when_the_block_fails(self) -> None:
        client = Controller()
        with pytest.raises(RuntimeError, match="lost"), scaler_paused(client):
            raise RuntimeError("lost")
        assert client.written(SCALER_CMD) == [False, True]

    def test_should_fail_when_the_controller_does_not_turn_the_scaler_off(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(agent_deploy, "SWITCH_TIMEOUT", sy.TimeSpan(0))
        client = Controller()
        client.deaf = True
        with pytest.raises(TimeoutError), scaler_paused(client):
            pass
        assert client.written(SCALER_CMD) == [False, True]


def start(
    monkeypatch: pytest.MonkeyPatch, fleet: Fleet, controller: Controller, *argv: str
) -> int:
    monkeypatch.setattr(sys, "argv", ["agent_deploy.py", *argv])
    monkeypatch.setattr(agent_deploy, "AWS", lambda: fleet)
    monkeypatch.setattr(agent_deploy, "metadata", lambda request: b"203.0.113.7")
    monkeypatch.setattr(agent_deploy, "parameter_store", lambda: None)
    monkeypatch.setattr(agent_deploy, "connect", lambda args, store: controller)
    return agent_deploy.main()


class TestMain:
    """Tests for the two actions of the script."""

    def test_should_stop_the_agent_on_each_runner(
        self, fleet: Fleet, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        controller = Controller()
        assert start(monkeypatch, fleet, controller, "stop") == 0
        assert fleet.sent == {UBUNTU: STOP_LINUX, WINDOWS: STOP_WINDOWS}
        assert controller.written(SCALER_CMD) == []

    def test_should_leave_the_agent_running_on_a_host_with_no_runner(
        self, fleet: Fleet, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        fleet.found[CACHE] = cache()
        assert start(monkeypatch, fleet, Controller(), "stop") == 0
        assert CACHE not in fleet.sent

    def test_should_change_no_runner_when_a_host_has_no_name(
        self, fleet: Fleet, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        fleet.found[CACHE] = cache(agent="")
        with pytest.raises(ValueError, match="i-0ddd"):
            start(monkeypatch, fleet, Controller(), "stop")
        assert fleet.sent == {}

    @pytest.mark.parametrize("action", ["stop", "install"])
    def test_should_change_no_runner_when_one_has_no_pool(
        self, fleet: Fleet, monkeypatch: pytest.MonkeyPatch, action: str
    ) -> None:
        fleet.found["i-0ccc"] = instance("other", state="stopped")
        argv = (action,) if action == "stop" else (action, "--commit", COMMIT)
        with pytest.raises(LookupError, match="i-0ccc"):
            start(monkeypatch, fleet, Controller(), *argv)
        assert fleet.sent == {}
        assert fleet.started == []

    def test_should_install_the_agent_with_the_scaler_off(
        self, fleet: Fleet, monkeypatch: pytest.MonkeyPatch, tmp_path: Path
    ) -> None:
        cert = tmp_path / "ca.crt"
        cert.write_bytes(b"certificate")
        fleet.found[WINDOWS] = instance(
            "windows-build-new", windows=True, state="stopped"
        )
        fleet.found[CACHE] = cache()
        controller = Controller()
        argv = ("install", "--commit", COMMIT, "--secure", "--ca-cert", str(cert))
        assert start(monkeypatch, fleet, controller, *argv) == 0
        ca = base64.b64encode(b"certificate").decode()
        assert f"{COMMIT} 203.0.113.7 {ca} ubuntu-build-bot " in fleet.sent[UBUNTU][0]
        assert fleet.sent[CACHE][0].endswith(f"{ca} --no-runner bazel_cache")
        assert fleet.started == [WINDOWS]
        assert controller.written(SCALER_CMD) == [False, True]
        assert controller.closed

    def test_should_exit_with_an_error_when_a_runner_fails(
        self, fleet: Fleet, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        fleet.statuses[UBUNTU] = ["Failed"]
        assert start(monkeypatch, fleet, Controller(), "stop") == 1
