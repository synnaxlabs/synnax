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
from synnax import tcp
from x import net


def new_server(rack: sy.Rack, name: str = "PLC") -> tcp.server.Server:
    return tcp.server.Server(
        rack=rack.key,
        name=name,
        address=net.Endpoint(host="10.0.0.2", port=502),
    )


@pytest.mark.tcp
class TestServerClient:
    def test_create_and_retrieve(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should store a server and retrieve it by key."""
        created = client.tcp.servers.create(new_server(rack))
        assert client.tcp.servers.retrieve(created.key) == created

    def test_create_many(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should create several servers in one call."""
        servers = client.tcp.servers.create(
            [new_server(rack, "A"), new_server(rack, "B")]
        )
        assert [s.name for s in servers] == ["A", "B"]

    def test_retrieve_by_rack(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the servers on a rack."""
        created = client.tcp.servers.create(new_server(rack))
        servers = client.tcp.servers.retrieve(rack=rack.key)
        assert [s.key for s in servers] == [created.key]

    def test_retrieve_status(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should fill the status of a server on request."""
        created = client.tcp.servers.create(new_server(rack))
        retrieved = client.tcp.servers.retrieve(created.key, include_status=True)
        assert retrieved.status is not None
        assert retrieved.status.details is not None
        assert retrieved.status.details.server == created.key

    def test_retrieve_missing(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no server has."""
        with pytest.raises(sy.NotFoundError):
            client.tcp.servers.retrieve(uuid4())

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        created = client.tcp.servers.create(new_server(rack))
        client.tcp.servers.dispatch(
            created.key,
            [
                tcp.server.set(tcp.server.SetPayload(path=["name"], value="R")),
                tcp.server.set(
                    tcp.server.SetPayload(path=["address", "port"], value=503)
                ),
            ],
        )
        stored = client.tcp.servers.retrieve(created.key)
        assert stored.name == "R"
        assert stored.address == net.Endpoint(host="10.0.0.2", port=503)

    def test_dispatch_missing(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no server has."""
        with pytest.raises(sy.NotFoundError):
            client.tcp.servers.dispatch(
                uuid4(), tcp.server.set(tcp.server.SetPayload(path=["name"], value="R"))
            )

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should delete a server."""
        created = client.tcp.servers.create(new_server(rack))
        client.tcp.servers.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.tcp.servers.retrieve(created.key)

    def test_create_existing_key(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should refuse a server whose key exists and keep the stored server."""
        created = client.tcp.servers.create(new_server(rack))
        name = created.name
        created.name = "Replaced"
        with pytest.raises(sy.ValidationError, match="already exists"):
            client.tcp.servers.create(created)
        assert client.tcp.servers.retrieve(created.key).name == name

    def test_create_missing_rack(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise a ValidationError for a rack that does not exist."""
        server = new_server(rack)
        server.rack = 999_999
        with pytest.raises(sy.ValidationError):
            client.tcp.servers.create(server)

    def test_retrieve_by_name(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should return one server for a plain name."""
        name = f"server {uuid4()}"
        created = client.tcp.servers.create(new_server(rack, name))
        assert client.tcp.servers.retrieve(name=name).key == created.key

    def test_retrieve_by_keys(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the servers with one of the keys."""
        a, b = client.tcp.servers.create([new_server(rack, "A"), new_server(rack, "B")])
        found = client.tcp.servers.retrieve(keys=[a.key, b.key])
        assert {x.key for x in found} == {a.key, b.key}

    def test_retrieve_or(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the servers that match any filter."""
        a, b = client.tcp.servers.create([new_server(rack, "A"), new_server(rack, "B")])
        found = client.tcp.servers.retrieve(or_=[{"key": [a.key]}, {"key": [b.key]}])
        assert {x.key for x in found} == {a.key, b.key}

    def test_retrieve_one_of_many(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise a MultipleFoundError when one server is wanted and two match."""
        client.tcp.servers.create([new_server(rack, "A"), new_server(rack, "B")])
        with pytest.raises(sy.MultipleFoundError):
            client.tcp.servers.retrieve(rack=rack.key, one=True)

    def test_retrieve_pages(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should page through the servers with a limit and a cursor."""
        client.tcp.servers.create([new_server(rack, "A"), new_server(rack, "B")])
        first = client.tcp.servers.retrieve(rack=rack.key, limit=1)
        assert len(first) == 1
        rest = client.tcp.servers.retrieve(
            rack=rack.key, limit=1, after=tcp.server.Cursor(key=first[0].key)
        )
        assert len(rest) == 1
        assert rest[0].key != first[0].key

    def test_dispatch_invalid(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise a ValidationError for an invalid result."""
        created = client.tcp.servers.create(new_server(rack))
        with pytest.raises(sy.ValidationError):
            client.tcp.servers.dispatch(
                created.key,
                tcp.server.set(tcp.server.SetPayload(path=["name"], value="")),
            )
