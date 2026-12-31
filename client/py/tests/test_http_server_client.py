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

import synnax as sy
from synnax.http import server
from x import net


def _create(client: sy.Synnax, rack: sy.Rack, name: str | None = None) -> server.Server:
    return client.http.servers.create(
        server.Server(
            rack=rack.key,
            name=name or f"Weather API {uuid4()}",
            address=net.Address(host="weather.example.com"),
        )
    )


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

    def test_create_existing_key(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise a validation error when the key exists."""
        created = _create(client, rack)
        with pytest.raises(sy.ValidationError, match="already exists"):
            client.http.servers.create(created)

    def test_retrieve_by_filter(self, client: sy.Synnax) -> None:
        """Should retrieve the servers that a filter field selects."""
        rack = client.racks.create(name="http_server_rack")
        first = _create(client, rack)
        second = _create(client, rack)
        got = client.http.servers.retrieve(rack=rack.key)
        assert {s.key for s in got} == {first.key, second.key}

    def test_retrieve_order(self, client: sy.Synnax) -> None:
        """Should page through servers by name without regard to case."""
        rack = client.racks.create(name="http_server_rack")
        suffix = uuid4()
        names = [f"c {suffix}", f"B {suffix}", f"a {suffix}"]
        for name in names:
            _create(client, rack, name)
        order = server.Order(field="name")
        pages: list[list[server.Server]] = []
        after: server.Cursor | None = None
        while page := client.http.servers.retrieve(
            rack=rack.key, order=order, after=after, limit=2
        ):
            pages.append(page)
            after = server.Cursor(key=page[-1].key, name=page[-1].name)
        assert [len(p) for p in pages] == [2, 1]
        assert [s.name for p in pages for s in p] == sorted(names, key=str.lower)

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

    def test_dispatch_invalid(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise a validation error and keep the server unchanged."""
        created = _create(client, rack)
        with pytest.raises(sy.ValidationError, match="name: required"):
            client.http.servers.dispatch(
                created.key, server.set(server.SetPayload(path=["name"], value=""))
            )
        assert client.http.servers.retrieve(created.key).name == created.handle

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should delete a server."""
        created = _create(client, rack)
        client.http.servers.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.http.servers.retrieve(created.key)
