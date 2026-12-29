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
from synnax import modbus
from x import net, patch
from x.testutil import untyped


def new_server(rack: sy.Rack, name: str | None = None) -> modbus.server.Server:
    return modbus.server.Server(
        rack=rack.key,
        name=name or f"PLC {uuid4()}",
        connection=modbus.server.TCPConnection(
            address=net.Address(host="localhost", port=502)
        ),
    )


def rename(name: str) -> modbus.server.Action:
    return modbus.server.set(patch.Set(path=["name"], value=name))


@pytest.mark.modbus
class TestServerClient:
    def test_create_and_retrieve(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.modbus.servers.create(new_server(rack))
        retrieved = client.modbus.servers.retrieve(created.key)
        assert retrieved == created
        assert isinstance(retrieved.connection, modbus.server.TCPConnection)
        assert retrieved.connection.unit_id == 255

    def test_create_many(self, client: sy.Synnax, rack: sy.Rack) -> None:
        names = [f"A {uuid4()}", f"B {uuid4()}"]
        servers = client.modbus.servers.create([new_server(rack, n) for n in names])
        assert [s.name for s in servers] == names

    def test_retrieve_by_rack(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.modbus.servers.create(new_server(rack))
        servers = client.modbus.servers.retrieve(rack=rack.key)
        assert [s.key for s in servers] == [created.key]

    def test_retrieve_status(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.modbus.servers.create(new_server(rack))
        retrieved = client.modbus.servers.retrieve(created.key, include_status=True)
        assert retrieved.status is not None
        assert retrieved.status.details is not None
        assert retrieved.status.details.server == created.key

    def test_retrieve_one_by_keyword(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.modbus.servers.create(new_server(rack, uuid4().hex))
        by_key: modbus.server.Server = client.modbus.servers.retrieve(
            key=created.key, rack=rack.key
        )
        by_name: modbus.server.Server = client.modbus.servers.retrieve(
            name=created.name, search_term=created.name
        )
        assert by_key.key == by_name.key == created.key

    def test_retrieve_missing(self, client: sy.Synnax) -> None:
        with pytest.raises(sy.NotFoundError):
            client.modbus.servers.retrieve(uuid4())

    def test_retrieve_none_key(self, client: sy.Synnax) -> None:
        """Should reject a key of None, since it would select every server."""
        with pytest.raises(sy.ValidationError, match="key is None"):
            untyped(client.modbus.servers.retrieve)(key=None)

    def test_dispatch_keeps_separate_edits(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        created = client.modbus.servers.create(new_server(rack))
        name = f"Renamed {uuid4()}"
        client.modbus.servers.dispatch(created.key, rename(name))
        client.modbus.servers.dispatch(
            created.key,
            modbus.server.set(patch.Set(path=["connection", "unit_id"], value=7)),
        )
        stored = client.modbus.servers.retrieve(created.key)
        assert stored.name == name
        assert isinstance(stored.connection, modbus.server.TCPConnection)
        assert stored.connection.unit_id == 7

    def test_dispatch_invalid(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.modbus.servers.create(new_server(rack))
        with pytest.raises(sy.ValidationError, match="name: required"):
            client.modbus.servers.dispatch(created.key, rename(""))

    def test_dispatch_missing(self, client: sy.Synnax) -> None:
        with pytest.raises(sy.NotFoundError):
            client.modbus.servers.dispatch(uuid4(), rename("Missing"))

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.modbus.servers.create(new_server(rack))
        client.modbus.servers.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.modbus.servers.retrieve(created.key)
