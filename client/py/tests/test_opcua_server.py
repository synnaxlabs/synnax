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


def new_server(rack: sy.Rack, name: str = "PLC") -> opcua.server.Server:
    return opcua.server.Server(
        rack=rack.key,
        name=name,
        connection=opcua.server.Connection(endpoint="opc.tcp://localhost:4840"),
    )


class ScanDriver:
    """Answers the next command to a scan task as a Driver does, on a thread that is
    listening before the constructor returns. join raises the error that ended the
    thread and returns the command."""

    def __init__(
        self,
        client: sy.Synnax,
        scan: sy.Task,
        variant: sy.status.Variant,
        message: str,
        description: str = "",
        data: dict[str, JsonValue] | None = None,
    ) -> None:
        self._client = client
        self._scan = scan
        self._reply = (variant, message, description, data)
        self._cmd: sy.task.Command | None = None
        self._error: BaseException | None = None
        self._ready = threading.Event()
        self._thread = threading.Thread(target=self._run)
        self._thread.start()
        self._ready.wait()

    def _run(self) -> None:
        try:
            with self._client.open_streamer("sy_task_cmd") as s:
                self._ready.set()
                while self._cmd is None:
                    f = s.read(timeout=5)
                    assert f is not None, "no command reached the scan task"
                    for raw in f["sy_task_cmd"]:
                        cmd = sy.task.Command.model_validate(raw)
                        if cmd.task == self._scan.key:
                            self._cmd = cmd
            variant, message, description, data = self._reply
            self._client.statuses.set(
                sy.task.Status(
                    variant=variant,
                    message=message,
                    description=description,
                    details=sy.task.StatusDetails(
                        running=False, cmd=self._cmd.key, data=data
                    ),
                    owner=sy.task.resource_id(self._scan.key),
                )
            )
        except BaseException as e:
            self._error = e
        finally:
            self._ready.set()

    def join(self) -> sy.task.Command:
        self._thread.join()
        if self._error is not None:
            raise self._error
        assert self._cmd is not None
        return self._cmd


def new_scan(client: sy.Synnax, rack: sy.Rack) -> tuple[opcua.server.Server, sy.Task]:
    server = client.opcua.servers.create(new_server(rack))
    scan = client.tasks.create(name="OPC UA Scanner", type="opc_scan", rack=rack.key)
    return server, scan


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

    def test_browse_missing_server(self, client: sy.Synnax) -> None:
        with pytest.raises(sy.NotFoundError):
            client.opcua.servers.browse(uuid4())

    def test_browse_without_scan_task(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server = client.opcua.servers.create(new_server(rack))
        with pytest.raises(sy.NotFoundError):
            client.opcua.servers.browse(server)

    def test_browse_reply(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server, scan = new_scan(client, rack)
        driver = ScanDriver(
            client,
            scan,
            sy.status.VARIANT_SUCCESS,
            "Browsed nodes",
            data={"channels": [TANK], "truncated": True},
        )
        result = client.opcua.servers.browse(server, node_id="ns=2;s=Line1")
        cmd = driver.join()
        assert cmd.type == "browse"
        assert cmd.args == {
            "device": str(server.key),
            "node_id": "ns=2;s=Line1",
            "field": "",
        }
        assert [n.name for n in result.nodes] == ["Tank"]
        assert result.nodes[0].data_type == sy.DataType.FLOAT32
        assert result.truncated
        assert result.warning is None

    def test_browse_warning_reply(self, client: sy.Synnax, rack: sy.Rack) -> None:
        server, scan = new_scan(client, rack)
        driver = ScanDriver(
            client,
            scan,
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
        server, scan = new_scan(client, rack)
        driver = ScanDriver(
            client,
            scan,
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
        server, scan = new_scan(client, rack)
        driver = ScanDriver(client, scan, sy.status.VARIANT_SUCCESS, "Browsed nodes")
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
        server, scan = new_scan(client, rack)
        driver = ScanDriver(
            client,
            scan,
            sy.status.VARIANT_SUCCESS,
            "Found variables",
            data={
                "channels": [{**TANK, "path": ["Line1", "Tank"]}],
                "truncated": True,
                "skipped": ["BadNodeIdUnknown"],
            },
        )
        result = client.opcua.servers.browse_variables(server, node_id="ns=2;s=Line1")
        cmd = driver.join()
        assert cmd.type == "browse_variables"
        assert cmd.args == {"device": str(server.key), "node_id": "ns=2;s=Line1"}
        assert [v.name for v in result.variables] == ["Tank"]
        assert result.variables[0].data_type == sy.DataType.FLOAT32
        assert result.variables[0].path == ["Line1", "Tank"]
        assert result.truncated
        assert result.skipped == ["BadNodeIdUnknown"]

    def test_browse_variables_error_reply(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        server, scan = new_scan(client, rack)
        driver = ScanDriver(
            client,
            scan,
            sy.status.VARIANT_ERROR,
            "Failed to find variables",
            "BadNodeIdUnknown",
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
        client.opcua.servers.dispatch(
            created.key,
            [
                opcua.server.set(opcua.server.SetPayload(path=["name"], value="Moved")),
                park,
            ],
        )
        retrieved = client.opcua.servers.retrieve(created.key)
        assert retrieved.name == "Moved"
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
