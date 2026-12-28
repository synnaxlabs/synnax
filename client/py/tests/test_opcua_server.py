#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import threading
from uuid import uuid4

import pytest
from pydantic import JsonValue

import synnax as sy
from synnax import opcua
from tests.driver import Driver, read_command, set_reply


def new_server(rack: sy.Rack, name: str | None = None) -> opcua.server.Server:
    return opcua.server.Server(
        rack=rack.key,
        name=name or f"PLC {uuid4()}",
        connection=opcua.server.Connection(endpoint="opc.tcp://localhost:4840"),
    )


def new_scan_driver(
    client: sy.Synnax,
    server: opcua.server.Server,
    variant: sy.status.Variant,
    message: str,
    description: str = "",
    data: dict[str, JsonValue] | None = None,
    node_id: str = "",
    command: str = "browse",
) -> Driver:
    """Creates the OPC UA scan task of the rack of server, and answers its next command,
    a command of node_id, with a status."""
    scan = client.tasks.create(
        sy.Task(name="OPC UA Scanner", type="opc_scan", rack=server.rack, internal=True)
    )

    def answer(ready: threading.Event) -> None:
        cmd = read_command(client, ready)
        assert cmd.task == scan.key
        assert cmd.type == command
        args = {"device": str(server.key), "node_id": node_id}
        if command == "browse":
            args["field"] = ""
        assert cmd.args == args
        set_reply(client, cmd, variant, message, description, data)

    return Driver(answer)


TANK: dict[str, JsonValue] = {
    "node_id": "ns=2;s=Tank",
    "name": "Tank",
    "node_class": "Variable",
    "data_type": "float32",
    "is_array": False,
    "field": "",
}


def new_command_channel(client: sy.Synnax) -> sy.Channel:
    return client.channels.create(
        name=f"opcua_valve_{uuid4().hex}", data_type=sy.DataType.FLOAT64, virtual=True
    )


def new_parked_write(
    client: sy.Synnax,
) -> tuple[opcua.server.WriteUnresolved, opcua.server.Action]:
    """Return a write of a new command channel parked at ns=2;s=Valve, and the action
    that sets it as the unresolved writes of a server."""
    ch = new_command_channel(client)
    unresolved = opcua.server.WriteUnresolved(
        key=str(ch.key), node="ns=2;s=Valve", channel=ch.key
    )
    return unresolved, opcua.server.set(
        opcua.server.SetPayload(
            path=["unresolved"], value=[unresolved.model_dump(mode="json")]
        )
    )


@pytest.mark.opcua
class TestServerClient:
    def test_create_and_retrieve(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.opcua.servers.create(new_server(rack))
        retrieved = client.opcua.servers.retrieve(created.key)
        assert retrieved == created
        assert isinstance(retrieved.connection.auth, opcua.server.AnonymousAuth)

    def test_create_many(self, client: sy.Synnax, rack: sy.Rack) -> None:
        names = [f"A {uuid4()}", f"B {uuid4()}"]
        servers = client.opcua.servers.create([new_server(rack, n) for n in names])
        assert [s.name for s in servers] == names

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

    def test_browse_missing_server(self, client: sy.Synnax) -> None:
        with pytest.raises(sy.NotFoundError):
            client.opcua.servers.browse(uuid4())

    def test_browse_without_scan_task(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server = client.opcua.servers.create(new_server(rack))
        with pytest.raises(sy.NotFoundError):
            client.opcua.servers.browse(server)

    def test_browse_reply(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server = client.opcua.servers.create(new_server(rack))
        driver = new_scan_driver(
            client,
            server,
            sy.status.VARIANT_SUCCESS,
            "Browsed nodes",
            data={"channels": [TANK], "truncated": True},
            node_id="ns=2;s=Line1",
        )
        result = client.opcua.servers.browse(server, node_id="ns=2;s=Line1")
        driver.join()
        assert [n.name for n in result.nodes] == ["Tank"]
        assert result.nodes[0].data_type == sy.DataType.FLOAT32
        assert result.truncated
        assert result.warning is None

    def test_browse_warning_reply(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server = client.opcua.servers.create(new_server(rack))
        driver = new_scan_driver(
            client,
            server,
            sy.status.VARIANT_WARNING,
            "Failed to list structure members",
            "BadTypeDefinitionInvalid",
            data={"channels": [TANK]},
        )
        result = client.opcua.servers.browse(server)
        driver.join()
        assert len(result.nodes) == 1
        assert result.warning == "BadTypeDefinitionInvalid"

    def test_browse_error_reply(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server = client.opcua.servers.create(new_server(rack))
        driver = new_scan_driver(
            client,
            server,
            sy.status.VARIANT_ERROR,
            "Failed to browse nodes",
            "BadNodeIdUnknown",
        )
        with pytest.raises(
            RuntimeError, match=r"^Failed to browse nodes: BadNodeIdUnknown$"
        ):
            client.opcua.servers.browse(server)
        driver.join()

    def test_browse_reply_without_data(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server = client.opcua.servers.create(new_server(rack))
        driver = new_scan_driver(
            client, server, sy.status.VARIANT_SUCCESS, "Browsed nodes"
        )
        with pytest.raises(RuntimeError):
            client.opcua.servers.browse(server)
        driver.join()

    def test_browse_node_types(self) -> None:
        result = opcua.server.BrowseResult.model_validate(
            {
                "nodes": [
                    {
                        "node_id": "ns=2;s=Tank",
                        "name": "Tank",
                        "node_class": "Variable",
                        "data_type": "float32",
                        "is_array": False,
                        "field": "",
                    },
                    {
                        "node_id": "ns=2;s=Folder",
                        "name": "Folder",
                        "node_class": "Object",
                        "data_type": "",
                        "is_array": False,
                    },
                ]
            }
        )
        assert result.nodes[0].data_type == sy.DataType.FLOAT32
        assert result.nodes[1].data_type is None
        assert not result.truncated

    def test_browse_variables_missing_server(self, client: sy.Synnax) -> None:
        with pytest.raises(sy.NotFoundError):
            client.opcua.servers.browse_variables(uuid4())

    def test_browse_variables_without_scan_task(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        server = client.opcua.servers.create(new_server(rack))
        with pytest.raises(sy.NotFoundError):
            client.opcua.servers.browse_variables(server)

    def test_browse_variables_reply(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server = client.opcua.servers.create(new_server(rack))
        driver = new_scan_driver(
            client,
            server,
            sy.status.VARIANT_SUCCESS,
            "Found variables",
            data={
                "channels": [{**TANK, "path": ["Line1", "Tank"]}],
                "truncated": True,
                "skipped": ["BadNodeIdUnknown"],
            },
            node_id="ns=2;s=Line1",
            command="browse_variables",
        )
        result = client.opcua.servers.browse_variables(server, node_id="ns=2;s=Line1")
        driver.join()
        assert [v.name for v in result.variables] == ["Tank"]
        assert result.variables[0].data_type == sy.DataType.FLOAT32
        assert result.variables[0].path == ["Line1", "Tank"]
        assert result.truncated
        assert result.skipped == ["BadNodeIdUnknown"]

    def test_browse_variables_error_reply(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        server = client.opcua.servers.create(new_server(rack))
        driver = new_scan_driver(
            client,
            server,
            sy.status.VARIANT_ERROR,
            "Failed to find variables",
            "BadNodeIdUnknown",
            command="browse_variables",
        )
        with pytest.raises(
            RuntimeError, match=r"^Failed to find variables: BadNodeIdUnknown$"
        ):
            client.opcua.servers.browse_variables(server)
        driver.join()

    def test_create_invalid_endpoint(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server = new_server(rack)
        server.connection.endpoint = "http://localhost:4840"
        with pytest.raises(sy.ValidationError):
            client.opcua.servers.create(server)

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply each action of a dispatch to the server."""
        created = client.opcua.servers.create(new_server(rack))
        unresolved, park = new_parked_write(client)
        name = f"Moved {uuid4()}"
        client.opcua.servers.dispatch(
            created.key,
            [
                opcua.server.set(opcua.server.SetPayload(path=["name"], value=name)),
                park,
            ],
        )
        retrieved = client.opcua.servers.retrieve(created.key)
        assert retrieved.name == name
        assert retrieved.unresolved == [unresolved]

    def test_dispatch_resolve(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should move a parked write into the writes at the resolved node."""
        created = client.opcua.servers.create(new_server(rack))
        unresolved, park = new_parked_write(client)
        client.opcua.servers.dispatch(
            created.key,
            [
                park,
                opcua.server.resolve(
                    opcua.server.ResolvePayload(
                        key=unresolved.key,
                        from_="ns=2;s=Valve",
                        node="nsu=urn:plc;s=Valve",
                        endpoint=created.connection.endpoint,
                    )
                ),
            ],
        )
        retrieved = client.opcua.servers.retrieve(created.key)
        assert retrieved.unresolved == []
        assert [w.node for w in retrieved.writes] == ["nsu=urn:plc;s=Valve"]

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

    def test_dispatch_pin_unsecured(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should refuse a pin on a server whose connection is not secured."""
        created = client.opcua.servers.create(new_server(rack))
        with pytest.raises(sy.ValidationError):
            client.opcua.servers.dispatch(
                created.key,
                opcua.server.pin(
                    opcua.server.PinPayload(
                        endpoint=created.connection.endpoint,
                        policy="Basic256Sha256",
                        certificate=uuid4(),
                    )
                ),
            )

    @pytest.mark.parametrize(
        "action",
        [
            opcua.server.disable_validation(opcua.server.DisableValidationPayload()),
            opcua.server.reset_trust(opcua.server.ResetTrustPayload()),
        ],
    )
    def test_dispatch_trust_unsecured(
        self, client: sy.Synnax, rack: sy.Rack, action: opcua.server.Action
    ) -> None:
        """Should refuse a trust action on a server whose connection is not secured."""
        created = client.opcua.servers.create(new_server(rack))
        with pytest.raises(sy.ValidationError):
            client.opcua.servers.dispatch(created.key, action)

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        created = client.opcua.servers.create(new_server(rack))
        client.opcua.servers.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.opcua.servers.retrieve(created.key)
