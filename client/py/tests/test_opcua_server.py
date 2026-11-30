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
from synnax import opcua


def new_server(rack: sy.Rack, name: str = "PLC") -> opcua.server.Server:
    return opcua.server.Server(
        rack=rack.key,
        name=name,
        connection=opcua.server.Connection(endpoint="opc.tcp://localhost:4840"),
    )


def new_command_channel(client: sy.Synnax) -> sy.Channel:
    return client.channels.create(
        name=f"opcua_valve_{uuid4().hex}", data_type=sy.DataType.FLOAT64, virtual=True
    )


@pytest.mark.opcua
class TestServerClient:
    def test_create_and_retrieve(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.opcua.servers.create(new_server(rack))
        retrieved = client.opcua.servers.retrieve(created.key)
        assert retrieved == created
        assert isinstance(retrieved.connection.auth, opcua.server.AnonymousAuth)

    def test_create_many(self, client: sy.Synnax, rack: sy.Rack) -> None:
        servers = client.opcua.servers.create(
            [new_server(rack, "A"), new_server(rack, "B")]
        )
        assert [s.name for s in servers] == ["A", "B"]

    def test_retrieve_by_rack(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.opcua.servers.create(new_server(rack))
        servers = client.opcua.servers.retrieve(rack=rack.key)
        assert [s.key for s in servers] == [created.key]

    def test_retrieve_status(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.opcua.servers.create(new_server(rack))
        retrieved = client.opcua.servers.retrieve(created.key, include_status=True)
        assert retrieved.status is not None
        assert retrieved.status.details is not None
        assert retrieved.status.details.server == created.key

    def test_retrieve_one_by_keyword(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.opcua.servers.create(new_server(rack, uuid4().hex))
        by_key: opcua.server.Server = client.opcua.servers.retrieve(
            key=created.key, rack=rack.key
        )
        by_name: opcua.server.Server = client.opcua.servers.retrieve(
            name=created.name, search_term=created.name
        )
        assert by_key.key == by_name.key == created.key

    def test_retrieve_order(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should page through servers by name without regard to case."""
        token = uuid4().hex
        names = [f"{token}b", f"{token}A", f"{token}c"]
        client.opcua.servers.create([new_server(rack, n) for n in names])
        order = opcua.server.Order(field="name")
        pages: list[list[opcua.server.Server]] = []
        after: opcua.server.Cursor | None = None
        while page := client.opcua.servers.retrieve(
            name=names, order=order, after=after, limit=2
        ):
            pages.append(page)
            after = opcua.server.Cursor(key=page[-1].key, name=page[-1].name)
        assert [len(p) for p in pages] == [2, 1]
        assert [s.name for p in pages for s in p] == sorted(names, key=str.lower)

    def test_retrieve_missing(self, client: sy.Synnax) -> None:
        with pytest.raises(sy.NotFoundError):
            client.opcua.servers.retrieve(uuid4())

    def test_create_invalid_endpoint(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server = new_server(rack)
        server.connection.endpoint = "http://localhost:4840"
        with pytest.raises(sy.ValidationError):
            client.opcua.servers.create(server)

    def test_update_identity(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.opcua.servers.create(new_server(rack))
        stored = client.opcua.servers.update(
            created.key,
            opcua.server.IdentityUpdate(
                rack=rack.key, name="Renamed", connection=created.connection
            ),
        )
        assert stored.name == "Renamed"
        assert client.opcua.servers.retrieve(created.key) == stored

    def test_update_configuration(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.opcua.servers.create(new_server(rack))
        index = client.channels.create(
            name=f"opcua_time_{uuid4().hex}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        data = client.channels.create(
            name=f"opcua_temp_{uuid4().hex}",
            data_type=sy.DataType.FLOAT64,
            index=index.key,
        )
        read = opcua.server.Read(
            key=str(data.key), node="i=2258", index=index.key, channel=data.key
        )
        stored = client.opcua.servers.update(
            created.key, opcua.server.ConfigurationUpdate(reads=[read])
        )
        assert stored.reads == [read]
        assert stored.name == created.name

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply each action of a dispatch to the server."""
        created = client.opcua.servers.create(new_server(rack))
        ch = new_command_channel(client)
        unresolved = opcua.server.WriteUnresolved(
            key=str(ch.key), node="ns=2;s=Valve", channel=ch.key
        )
        client.opcua.servers.dispatch(
            created.key,
            [
                opcua.server.set(opcua.server.SetPayload(path=["name"], value="Moved")),
                opcua.server.set(
                    opcua.server.SetPayload(
                        path=["unresolved"], value=[unresolved.model_dump(mode="json")]
                    )
                ),
            ],
        )
        retrieved = client.opcua.servers.retrieve(created.key)
        assert retrieved.name == "Moved"
        assert retrieved.unresolved == [unresolved]

    def test_dispatch_invalid(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should reject an unresolved binding that names its namespace by URI."""
        created = client.opcua.servers.create(new_server(rack))
        ch = new_command_channel(client)
        value: JsonValue = [
            {
                "kind": "write",
                "key": str(ch.key),
                "node": "nsu=urn:a;s=Valve",
                "channel": ch.key,
            }
        ]
        with pytest.raises(sy.ValidationError):
            client.opcua.servers.dispatch(
                created.key,
                opcua.server.set(
                    opcua.server.SetPayload(path=["unresolved"], value=value)
                ),
            )

    def test_dispatch_missing(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError for a key that no server has."""
        with pytest.raises(sy.NotFoundError):
            client.opcua.servers.dispatch(
                uuid4(),
                opcua.server.set(opcua.server.SetPayload(path=["name"], value="X")),
            )

    def test_dispatch_empty(self, client: sy.Synnax) -> None:
        """Should do nothing and not check the key for an empty dispatch."""
        client.opcua.servers.dispatch(uuid4(), [])

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.opcua.servers.create(new_server(rack))
        client.opcua.servers.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.opcua.servers.retrieve(created.key)
