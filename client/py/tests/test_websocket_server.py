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
from pydantic import JsonValue

import synnax as sy
from synnax import websocket
from synnax.http import auth
from tests.bus import create_channels, new_websocket_server
from x import http, net


@pytest.mark.websocket
class TestServerClient:
    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        created = client.websocket.servers.create(new_websocket_server(rack))
        name = f"Renamed {uuid4()}"
        client.websocket.servers.dispatch(
            created.key,
            [
                websocket.server.set(
                    websocket.server.SetPayload(path=["name"], value=name)
                ),
                websocket.server.set(
                    websocket.server.SetPayload(path=["path"], value="/stream")
                ),
                websocket.server.set(
                    websocket.server.SetPayload(path=["max_message_size"], value=4096)
                ),
            ],
        )
        stored = client.websocket.servers.retrieve(created.key)
        assert stored.name == name
        assert stored.path == "/stream"
        assert stored.max_message_size == 4096
        assert stored.address == net.Address(host="feed.example.com")

    def test_dispatch_reject_max_message_size(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should refuse a maximum message size of zero and keep the stored one."""
        created = client.websocket.servers.create(new_websocket_server(rack))
        with pytest.raises(
            sy.ValidationError,
            match="max_message_size: must be greater than or equal to 1",
        ):
            client.websocket.servers.dispatch(
                created.key,
                websocket.server.set(
                    websocket.server.SetPayload(path=["max_message_size"], value=0)
                ),
            )
        stored = client.websocket.servers.retrieve(created.key)
        assert stored.max_message_size == 16777216

    def test_dispatch_reads_and_writes(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should store the channels that deploys made, with their keys as they are."""
        y, cmd = create_channels(client)
        created = client.websocket.servers.create(new_websocket_server(rack))
        reads: dict[str, JsonValue] = {"a#m": {"channels": {"/y": y.key}}}
        writes: dict[str, JsonValue] = {"t#f": {"channel": cmd.key}}
        client.websocket.servers.dispatch(
            created.key,
            [
                websocket.server.set(
                    websocket.server.SetPayload(path=["reads"], value=reads)
                ),
                websocket.server.set(
                    websocket.server.SetPayload(path=["writes"], value=writes)
                ),
            ],
        )
        stored = client.websocket.servers.retrieve(created.key)
        assert stored.reads == {
            "a#m": websocket.server.ReadChannels(channels={"/y": y.key})
        }
        assert stored.writes == {"t#f": websocket.server.WriteChannel(channel=cmd.key)}

    def test_create_connection(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should store the transport, path, query, login, and headers of a server."""
        token = client.secrets.create(name=f"Feed token {uuid4()}", value="abc").key
        server = new_websocket_server(rack)
        server.transport = sy.tls.PlaintextTransport()
        server.path = "/stream"
        server.query = [http.QueryParam(parameter="topic", value="temps")]
        server.auth = auth.BearerAuth(token=token)
        server.headers = [http.Header(name="Sec-WebSocket-Protocol", value="json")]
        created = client.websocket.servers.create(server)
        stored = client.websocket.servers.retrieve(created.key)
        assert stored.transport == sy.tls.PlaintextTransport()
        assert stored.path == "/stream"
        assert stored.query == server.query
        assert stored.auth == auth.BearerAuth(token=token)
        assert stored.headers == server.headers

    def test_create_missing_secret(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should refuse a login that names a secret the Core does not hold."""
        server = new_websocket_server(rack)
        server.auth = auth.BearerAuth(token=uuid4())
        with pytest.raises(
            sy.ValidationError, match=r"auth\.token: secret \S+ does not exist"
        ):
            client.websocket.servers.create(server)


@pytest.mark.websocket
class TestServer:
    def test_defaults(self) -> None:
        """Should hold no reads or writes and a disconnected status by default."""
        server = websocket.server.Server(
            rack=1, name="Feed", address=net.Address(host="feed.example.com")
        )
        assert server.reads == {}
        assert server.writes == {}
        assert isinstance(server.transport, sy.tls.TLSTransport)
        assert server.auth == auth.NoneAuth()
        assert server.max_message_size == 16777216
        details = websocket.server.StatusDetails(rack=1, server=server.key)
        assert details.connected is False
