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
import synnax as sy

from common import channel_name
from conftest import (
    ChannelStore,
    Client,
    Clock,
    Fleet,
    Server,
    Streamer,
    disabled_log,
    github,
    instance,
)
from dispatch import (
    HEARTBEAT,
    READ_TIMEOUT,
    REFRESH,
    Handlers,
    Listener,
    handlers,
    main,
)
from registry import RunnerRegistry

FIRST = "ubuntu-build-bot-i-0f44"
SECOND = "ubuntu-build-bot-i-0a21"


class Stored(ChannelStore):
    def retrieve(self, name: str, /) -> sy.Channel:
        if name not in self.stored:
            raise sy.NotFoundError(name)
        return self.stored[name]


class Core(Client):
    """Retrieves channels by name and records the channels of each streamer open."""

    def __init__(self) -> None:
        super().__init__()
        self.channels: Stored = Stored()
        self.opened: list[list[str]] = []

    def open_streamer(self, *args: object, **kwargs: object) -> Streamer:
        channels = args[0]
        assert isinstance(channels, list)
        self.opened.append(channels)
        return super().open_streamer()


def create_command_channel(client: Core, runner: str) -> str:
    name = channel_name("ec2_cmd", runner=runner)
    client.channels.create(
        [sy.Channel(name=name, data_type=sy.DataType.BOOLEAN, virtual=True)],
        retrieve_if_name_exists=True,
    )
    return name


def listener(client: Core, *, registry: Path, commands: Handlers) -> Listener:
    return Listener(
        client=client,
        commands=commands,
        log=disabled_log(client),
        registry=registry,
    )


class TestListener:
    """Tests for streaming the runners' command channels and dispatching each write."""

    def test_should_handle_a_command_on_a_channel_created_after_start(
        self, tmp_path: Path
    ) -> None:
        client = Core()
        registry = RunnerRegistry(tmp_path / "registry.json")
        registry.add({FIRST: set()}, found={})
        first = create_command_channel(client, FIRST)
        stopped: list[str] = []
        listening = listener(
            client,
            registry=registry.path,
            commands={"ec2_cmd": {False: stopped.append}},
        )
        listening.step(0.0)
        assert client.opened == [[first]]
        registry.add({SECOND: set()}, found={})
        second = create_command_channel(client, SECOND)
        client.streamed.append({second: [False]})
        listening.step(REFRESH)
        assert client.opened == [[first], [second, first]]
        assert stopped == [SECOND]

    def test_should_log_the_first_refresh_with_no_channels(
        self, tmp_path: Path, sleeps: list[sy.TimeSpan]
    ) -> None:
        client = Core()
        registry = RunnerRegistry(tmp_path / "registry.json")
        registry.add({FIRST: set()}, found={})
        listening = listener(client, registry=registry.path, commands={"ec2_cmd": {}})
        listening.step(0.0)
        assert client.written("log") == [["listening on 0/1 channels"]]
        assert client.opened == []
        assert sleeps == [READ_TIMEOUT]


class TestHandlers:
    """Tests for the instance that a command goes to."""

    def test_should_pass_over_an_instance_a_runner_registered_since_claims(
        self, tmp_path: Path
    ) -> None:
        aws = Fleet({"i-0f44aa": instance("stopped"), "i-0f44bb": instance("stopped")})
        registry = RunnerRegistry(tmp_path / "registry.json")
        commands = handlers(
            aws=aws, github=github(Server(Clock())), registry=registry.path
        )["ec2_cmd"]
        with pytest.raises(LookupError):
            commands[True](FIRST)
        registry.add({FIRST: set(), f"{FIRST}bb": set()}, found={})
        commands[True](FIRST)
        commands[False](FIRST)
        params = {"InstanceIds": ["i-0f44aa"]}
        assert aws.calls == [
            ("start_instances", "us-east-2", params),
            ("stop_instances", "us-east-2", params),
        ]


class Interrupted(Streamer):
    """Presses Ctrl+C once every streamed frame is read."""

    def read(self, *, timeout: sy.TimeSpan) -> dict:
        frame = super().read(timeout=timeout)
        if frame is None:
            raise KeyboardInterrupt
        return frame


class Listened(Core):
    """The Core of a dispatcher that runs until its streamed frames are read."""

    def open_streamer(self, *args: object, **kwargs: object) -> Streamer:
        super().open_streamer(*args)
        return Interrupted(self)


class TestMain:
    """Tests for the process from its start to Ctrl+C."""

    @pytest.mark.usefixtures("interrupts")
    def test_should_act_on_commands_until_it_is_interrupted(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, github_app: Server
    ) -> None:
        registry = RunnerRegistry(tmp_path / "registry.json")
        registry.add({FIRST: set(), f"{FIRST}bb": set()}, found={})
        client = Listened()
        client.streamed.append({create_command_channel(client, FIRST): [False]})
        aws = Fleet({"i-0f44aa": instance("running"), "i-0f44bb": instance("running")})
        monkeypatch.setattr("sys.argv", ["dispatch.py"])
        with pytest.raises(KeyboardInterrupt):
            main(
                connect=lambda args, store: client,
                create_aws=lambda: aws,
                send=github_app,
                registry=registry.path,
            )
        params = {"InstanceIds": ["i-0f44aa"]}
        assert aws.calls == [("stop_instances", "us-east-2", params)]
        assert client.written(HEARTBEAT)[-1] is False
        assert client.closed == 1
