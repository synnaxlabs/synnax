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
from x import http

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
