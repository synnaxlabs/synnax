#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pytest

import synnax as sy
from synnax.http import server
from x import net


def new_server(rack: sy.Rack, name: str | None = None) -> server.Server:
    return server.Server(
        rack=rack.key,
        name=name or f"Weather API {uuid4()}",
        address=net.Address(host="weather.example.com"),
    )


def _create(client: sy.Synnax, rack: sy.Rack, name: str | None = None) -> server.Server:
    return client.http.servers.create(new_server(rack, name))


@pytest.mark.http
class TestHTTPServerClient:
    def test_create_and_retrieve_by_key(self, client: sy.Synnax) -> None:
        """Should create a server and retrieve it by key with its status."""
        rack = client.racks.create(name="http_server_rack")
        created = _create(client, rack)
        got = client.http.servers.retrieve(created.key, include_status=True)
        assert got.address.host == "weather.example.com"
        assert got.rack == rack.key
        assert got.status is not None
        assert got.status.details is not None
        assert got.status.details.server == created.key

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply set actions in order and keep the other fields."""
        created = _create(client, rack)
        name = f"Forecast API {uuid4()}"
        client.http.servers.dispatch(
            created.key,
            [
                server.set(server.SetPayload(path=["name"], value=name)),
                server.set(server.SetPayload(path=["base_path"], value="/v2")),
            ],
        )
        got = client.http.servers.retrieve(created.key)
        assert got.name == name
        assert got.base_path == "/v2"
        assert got.address == created.address
