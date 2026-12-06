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
from synnax import udp
from x import net


def new_socket(rack: sy.Rack, name: str = "Telemetry") -> udp.socket.Socket:
    """Returns a socket. It holds the only endpoint values of the tests."""
    return udp.socket.Socket(
        rack=rack.key,
        name=name,
        local=net.BindAddress(host="0.0.0.0", port=5000),
        remote=net.Endpoint(host="10.0.0.2", port=5001),
    )


@pytest.mark.udp
class TestSocketClient:
    def test_create_and_retrieve(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should store a socket and retrieve it by key."""
        created = client.udp.sockets.create(new_socket(rack))
        assert client.udp.sockets.retrieve(created.key) == created

    def test_create_many(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should create several sockets in one call."""
        sockets = client.udp.sockets.create(
            [new_socket(rack, "A"), new_socket(rack, "B")]
        )
        assert [s.name for s in sockets] == ["A", "B"]

    def test_retrieve_by_rack(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the sockets on a rack."""
        created = client.udp.sockets.create(new_socket(rack))
        sockets = client.udp.sockets.retrieve(rack=rack.key)
        assert [s.key for s in sockets] == [created.key]

    def test_retrieve_status(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should fill the status of a socket on request."""
        created = client.udp.sockets.create(new_socket(rack))
        retrieved = client.udp.sockets.retrieve(created.key, include_status=True)
        assert retrieved.status is not None
        assert retrieved.status.details is not None
        assert retrieved.status.details.socket == created.key

    def test_retrieve_missing(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no socket has."""
        with pytest.raises(sy.NotFoundError):
            client.udp.sockets.retrieve(uuid4())

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        created = client.udp.sockets.create(new_socket(rack))
        client.udp.sockets.dispatch(
            created.key,
            [
                udp.socket.set(udp.socket.SetPayload(path=["name"], value="R")),
            ],
        )
        stored = client.udp.sockets.retrieve(created.key)
        assert stored == created.model_copy(update={"name": "R"})

    def test_dispatch_missing(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no socket has."""
        with pytest.raises(sy.NotFoundError):
            client.udp.sockets.dispatch(
                uuid4(), udp.socket.set(udp.socket.SetPayload(path=["name"], value="R"))
            )

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should delete a socket."""
        created = client.udp.sockets.create(new_socket(rack))
        client.udp.sockets.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.udp.sockets.retrieve(created.key)

    def test_create_existing_key(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should refuse a socket whose key exists and keep the stored socket."""
        created = client.udp.sockets.create(new_socket(rack))
        name = created.name
        created.name = "Replaced"
        with pytest.raises(sy.ValidationError, match="already exists"):
            client.udp.sockets.create(created)
        assert client.udp.sockets.retrieve(created.key).name == name

    def test_create_missing_rack(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise a ValidationError for a rack that does not exist."""
        socket = new_socket(rack)
        socket.rack = 999_999
        with pytest.raises(sy.ValidationError):
            client.udp.sockets.create(socket)

    def test_retrieve_by_name(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should return one socket for a plain name."""
        name = f"socket {uuid4()}"
        created = client.udp.sockets.create(new_socket(rack, name))
        assert client.udp.sockets.retrieve(name=name).key == created.key

    def test_retrieve_by_keys(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the sockets with one of the keys."""
        a, b = client.udp.sockets.create([new_socket(rack, "A"), new_socket(rack, "B")])
        found = client.udp.sockets.retrieve(keys=[a.key, b.key])
        assert {x.key for x in found} == {a.key, b.key}

    def test_retrieve_or(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the sockets that match any filter."""
        a, b = client.udp.sockets.create([new_socket(rack, "A"), new_socket(rack, "B")])
        found = client.udp.sockets.retrieve(or_=[{"key": [a.key]}, {"key": [b.key]}])
        assert {x.key for x in found} == {a.key, b.key}

    def test_retrieve_one_of_many(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise a MultipleFoundError when one socket is wanted and two match."""
        client.udp.sockets.create([new_socket(rack, "A"), new_socket(rack, "B")])
        with pytest.raises(sy.MultipleFoundError):
            client.udp.sockets.retrieve(rack=rack.key, one=True)

    def test_retrieve_pages(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should page through the sockets with a limit and a cursor."""
        client.udp.sockets.create([new_socket(rack, "A"), new_socket(rack, "B")])
        first = client.udp.sockets.retrieve(rack=rack.key, limit=1)
        assert len(first) == 1
        rest = client.udp.sockets.retrieve(
            rack=rack.key, limit=1, after=udp.socket.Cursor(key=first[0].key)
        )
        assert len(rest) == 1
        assert rest[0].key != first[0].key

    def test_dispatch_invalid(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise a ValidationError for an invalid result."""
        created = client.udp.sockets.create(new_socket(rack))
        with pytest.raises(sy.ValidationError):
            client.udp.sockets.dispatch(
                created.key,
                udp.socket.set(udp.socket.SetPayload(path=["name"], value="")),
            )
