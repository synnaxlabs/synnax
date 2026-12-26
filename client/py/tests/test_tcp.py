#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from tests.task_targets import TaskTargets
from x.strings import random_name
from x.testutil import untyped

SERVER = {
    "key": "22222222-2222-4222-8222-222222222222",
    "rack": 1,
    "name": "Telemetry feed",
    "address": {"host": "10.0.0.5", "port": 5020},
}


@pytest.mark.tcp
class TestTCPServer:
    """Tests for the typed TCP server schema."""

    def test_parse(self) -> None:
        """Should parse a server and keep its address."""
        server = sy.tcp.server.Server.model_validate(SERVER)
        assert server.address.host == "10.0.0.5"
        assert server.address.port == 5020
        assert server.status is None

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"address": {"host": "", "port": 5020}},
            {"address": {"host": "10.0.0.5", "port": 0}},
            {"address": {"host": "10.0.0.5"}},
        ],
    )
    def test_reject_invalid(self, change: dict[str, object]) -> None:
        """Should reject an invalid server."""
        with pytest.raises(ValidationError):
            sy.tcp.server.Server.model_validate({**SERVER, **change})

    def test_set_action(self) -> None:
        """Should build a set action on the port of a server."""
        action = sy.tcp.server.set(
            sy.tcp.server.SetPayload(path=["address", "port"], value=6000)
        )
        assert action.type == "set"
        assert action.set.path == ["address", "port"]

    def test_resource_id(self) -> None:
        """Should name the TCP server type in its resource ID."""
        key = uuid4()
        assert sy.tcp.server.resource_id(key).type == "tcp_server"


@pytest.mark.tcp
class TestTCPTask:
    """Tests for the TCP server that a TCP read or write task names."""

    @pytest.mark.parametrize("task_type", [sy.tcp.ReadTask, sy.tcp.WriteTask])
    def test_no_server_by_default(
        self, task_type: type[sy.tcp.ReadTask | sy.tcp.WriteTask]
    ) -> None:
        """Should name no server when the task gets none."""
        assert task_type(name="Pump").config.device is None

    @pytest.mark.parametrize("task_type", [sy.tcp.ReadTask, sy.tcp.WriteTask])
    def test_server_in_payload(
        self, task_type: type[sy.tcp.ReadTask | sy.tcp.WriteTask]
    ) -> None:
        """Should put the key of the server in the config of the task payload."""
        key = uuid4()
        task = task_type(name="Pump", device=key)
        assert task.config.device == key
        assert task.to_payload().config["device"] == str(key)

    @pytest.mark.parametrize("task_type", [sy.tcp.ReadTask, sy.tcp.WriteTask])
    def test_reject_device_key(
        self, task_type: type[sy.tcp.ReadTask | sy.tcp.WriteTask]
    ) -> None:
        """Should refuse the key of a legacy device in place of a server key."""
        with pytest.raises(ValidationError):
            untyped(task_type)(name="Pump", device="legacy-device")

    @pytest.mark.parametrize("task_type", [sy.tcp.ReadTask, sy.tcp.WriteTask])
    def test_configure_on_server(
        self,
        task_type: type[sy.tcp.ReadTask | sy.tcp.WriteTask],
        client: sy.Synnax,
        task_targets: TaskTargets,
    ) -> None:
        """Should configure a task on a server and put it on the rack of the
        server."""
        server = task_targets.tcp_server()
        task = client.tasks.configure(task_type(name=random_name(), device=server))
        stored = client.tasks.retrieve(key=task.key)
        assert stored.rack == task_targets.rack
        assert task_type(stored).config.device == server

    @pytest.mark.parametrize("task_type", [sy.tcp.ReadTask, sy.tcp.WriteTask])
    def test_attach_keeps_server(
        self,
        task_type: type[sy.tcp.ReadTask | sy.tcp.WriteTask],
        client: sy.Synnax,
        task_targets: TaskTargets,
    ) -> None:
        """Should keep the server of a task when task_targets attaches its config."""
        server = task_targets.tcp_server()
        task = task_type(name=random_name(), device=server)
        task_targets.attach(task.config)
        assert task.config.device == server
        client.tasks.configure(task)
        assert task_type(client.tasks.retrieve(key=task.key)).config.device == server

    @pytest.mark.parametrize("task_type", [sy.tcp.ReadTask, sy.tcp.WriteTask])
    def test_reject_missing_server(
        self, task_type: type[sy.tcp.ReadTask | sy.tcp.WriteTask], client: sy.Synnax
    ) -> None:
        """Should refuse to configure a task on a server that the Core does not
        hold."""
        with pytest.raises(
            sy.ValidationError, match=r"config\.device: tcp_server \S+ does not exist"
        ):
            client.tasks.configure(task_type(name=random_name(), device=uuid4()))
