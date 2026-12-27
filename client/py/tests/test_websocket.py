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
from x import http
from x.strings import random_name
from x.testutil import untyped

SERVER = {
    "key": "22222222-2222-4222-8222-222222222222",
    "rack": 1,
    "name": "Telemetry feed",
    "address": {"host": "feed.example.com"},
}


@pytest.mark.websocket
class TestWebSocketServer:
    """Tests for the typed WebSocket server schema."""

    def test_parse(self) -> None:
        """Should parse a server and fill in its defaults."""
        server = sy.websocket.server.Server.model_validate(SERVER)
        assert server.address.host == "feed.example.com"
        assert server.address.port is None
        assert isinstance(server.transport, sy.tls.TLSTransport)
        assert isinstance(server.auth, sy.http.auth.NoneAuth)
        assert server.path == ""
        assert server.query == []
        assert server.headers == []
        assert server.max_message_size == 16777216
        assert server.reads == {}
        assert server.writes == {}
        assert server.status is None

    def test_parse_connection(self) -> None:
        """Should parse the path, query, login, and headers of a connection."""
        token = uuid4()
        server = sy.websocket.server.Server.model_validate(
            {
                **SERVER,
                "transport": {"type": "plaintext"},
                "path": "/stream",
                "query": [{"parameter": "topic", "value": "temps"}],
                "auth": {"type": "bearer", "token": str(token)},
                "headers": [{"name": "Sec-WebSocket-Protocol", "value": "json"}],
                "max_message_size": 1024,
            }
        )
        assert isinstance(server.transport, sy.tls.PlaintextTransport)
        assert server.path == "/stream"
        assert server.query == [http.QueryParam(parameter="topic", value="temps")]
        assert server.auth == sy.http.auth.BearerAuth(token=token)
        assert server.headers == [
            http.Header(name="Sec-WebSocket-Protocol", value="json")
        ]
        assert server.max_message_size == 1024

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"address": {"host": ""}},
            {"address": {"host": "feed.example.com", "port": 0}},
            {"max_message_size": 0},
            {"max_message_size": 268435457},
            {"query": [{"parameter": ""}]},
            {"headers": [{"name": ""}]},
            {"auth": {"type": "bearer"}},
            {"auth": {"type": "oauth"}},
        ],
    )
    def test_reject_invalid(self, change: dict[str, object]) -> None:
        """Should reject an invalid server."""
        with pytest.raises(ValidationError):
            sy.websocket.server.Server.model_validate({**SERVER, **change})

    def test_set_action(self) -> None:
        """Should build a set action on the maximum message size of a server."""
        action = sy.websocket.server.set(
            sy.websocket.server.SetPayload(path=["max_message_size"], value=4096)
        )
        assert action.type == "set"
        assert action.set.path == ["max_message_size"]
        assert action.set.value == 4096

    def test_resource_id(self) -> None:
        """Should name the WebSocket server type in its resource ID."""
        key = uuid4()
        assert sy.websocket.server.resource_id(key).type == "websocket_server"


@pytest.mark.websocket
class TestWebSocketTask:
    """Tests for the WebSocket server that a WebSocket read or write task names."""

    @pytest.mark.parametrize(
        ("task_type", "type_"),
        [
            (sy.websocket.ReadTask, "websocket_read"),
            (sy.websocket.WriteTask, "websocket_write"),
        ],
    )
    def test_payload_type(
        self,
        task_type: type[sy.websocket.ReadTask | sy.websocket.WriteTask],
        type_: str,
    ) -> None:
        """Should create a task of the WebSocket type."""
        assert task_type(name="Feed").to_payload().type == type_

    @pytest.mark.parametrize(
        "task_type", [sy.websocket.ReadTask, sy.websocket.WriteTask]
    )
    def test_no_server_by_default(
        self, task_type: type[sy.websocket.ReadTask | sy.websocket.WriteTask]
    ) -> None:
        """Should name no server when the task gets none."""
        assert task_type(name="Feed").config.device is None

    @pytest.mark.parametrize(
        "task_type", [sy.websocket.ReadTask, sy.websocket.WriteTask]
    )
    def test_server_in_payload(
        self, task_type: type[sy.websocket.ReadTask | sy.websocket.WriteTask]
    ) -> None:
        """Should put the key of the server in the config of the task payload."""
        key = uuid4()
        task = task_type(name="Feed", device=key)
        assert task.config.device == key
        assert task.to_payload().config["device"] == str(key)

    @pytest.mark.parametrize(
        "task_type", [sy.websocket.ReadTask, sy.websocket.WriteTask]
    )
    def test_reject_device_key(
        self, task_type: type[sy.websocket.ReadTask | sy.websocket.WriteTask]
    ) -> None:
        """Should refuse the key of a legacy device in place of a server key."""
        with pytest.raises(ValidationError):
            untyped(task_type)(name="Feed", device="legacy-device")

    @pytest.mark.parametrize(
        "task_type", [sy.websocket.ReadTask, sy.websocket.WriteTask]
    )
    def test_configure_on_server(
        self,
        task_type: type[sy.websocket.ReadTask | sy.websocket.WriteTask],
        client: sy.Synnax,
        task_targets: TaskTargets,
    ) -> None:
        """Should configure a task on a server and put it on the rack of the
        server."""
        server = task_targets.websocket_server()
        task = client.tasks.configure(task_type(name=random_name(), device=server))
        stored = client.tasks.retrieve(key=task.key)
        assert stored.rack == task_targets.rack
        assert task_type(stored).config.device == server

    @pytest.mark.parametrize(
        "task_type", [sy.websocket.ReadTask, sy.websocket.WriteTask]
    )
    def test_attach_keeps_server(
        self,
        task_type: type[sy.websocket.ReadTask | sy.websocket.WriteTask],
        client: sy.Synnax,
        task_targets: TaskTargets,
    ) -> None:
        """Should keep the server of a task when task_targets attaches its config."""
        server = task_targets.websocket_server()
        task = task_type(name=random_name(), device=server)
        task_targets.attach(task.config)
        assert task.config.device == server
        client.tasks.configure(task)
        assert task_type(client.tasks.retrieve(key=task.key)).config.device == server

    @pytest.mark.parametrize(
        "task_type", [sy.websocket.ReadTask, sy.websocket.WriteTask]
    )
    def test_reject_missing_server(
        self,
        task_type: type[sy.websocket.ReadTask | sy.websocket.WriteTask],
        client: sy.Synnax,
    ) -> None:
        """Should refuse to configure a task on a server that the Core does not
        hold."""
        with pytest.raises(
            sy.ValidationError,
            match=r"config\.device: websocket_server \S+ does not exist",
        ):
            client.tasks.configure(task_type(name=random_name(), device=uuid4()))
