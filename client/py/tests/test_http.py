#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, ClassVar
from uuid import UUID, uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from tests.json_value import arr, obj
from tests.task_targets import TaskTargets
from x import http, net
from x.strings import random_name


@pytest.fixture
def http_server(client: sy.Synnax, task_targets: TaskTargets) -> sy.http.server.Key:
    """Creates an HTTP server on the rack of task_targets."""
    return client.http.servers.create(
        sy.http.server.Server(
            rack=task_targets.rack,
            name="Weather API",
            address=net.Address(host="127.0.0.1", port=8080),
        )
    ).key


@pytest.mark.http
class TestHTTPReadTask:
    """Tests for HTTP Read Task configuration and validation."""

    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "basic_get_endpoint",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "rate": 1.0,
                    "data_saving_disabled": False,
                    "auto_start": False,
                    "endpoints": [
                        {
                            "key": "ep-1",
                            "method": "GET",
                            "path": "/api/v1/data",
                        },
                    ],
                },
            },
            {
                "name": "post_endpoint_with_body",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "rate": 5.0,
                    "data_saving_disabled": True,
                    "auto_start": True,
                    "endpoints": [
                        {
                            "key": "ep-2",
                            "method": "POST",
                            "path": "/api/v1/query",
                            "body": '{"filter": "active"}',
                        },
                    ],
                },
            },
            {
                "name": "multiple_endpoints",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "rate": 2.0,
                    "data_saving_disabled": False,
                    "auto_start": False,
                    "endpoints": [
                        {
                            "key": "ep-1",
                            "method": "GET",
                            "path": "/api/v1/data",
                        },
                        {
                            "key": "ep-2",
                            "method": "GET",
                            "path": "/api/v1/metrics",
                        },
                    ],
                },
            },
            {
                "name": "endpoint_with_headers_and_query_params",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "rate": 1.0,
                    "data_saving_disabled": False,
                    "auto_start": False,
                    "endpoints": [
                        {
                            "key": "ep-1",
                            "method": "GET",
                            "path": "/api/v1/data",
                            "headers": [
                                {"name": "Accept", "value": "application/json"}
                            ],
                            "query_params": [{"parameter": "scale", "value": "2.0"}],
                        },
                    ],
                },
            },
        ],
    )
    def test_parse_http_read_task(self, test_data: dict[str, object]) -> None:
        """Test that ReadConfig can parse various endpoint configurations."""
        sy.http.ReadConfig.model_validate(test_data["data"])

    def test_rejects_a_legacy_device_key(self) -> None:
        """Should reject a device key that is not an HTTP server key."""
        with pytest.raises(ValidationError):
            sy.http.ReadConfig.model_validate({"device": "http-device-key"})

    def test_no_server_by_default(self) -> None:
        """Should leave the server absent when none is given."""
        assert sy.http.ReadTask().config.device is None

    def test_read_task_auto_key_generation(self) -> None:
        """Test that the ReadTask assigns keys to endpoints missing one."""
        task = sy.http.ReadTask(
            name="test",
            device=uuid4(),
            endpoints=[sy.http.ReadEndpoint(path="/api/v1/data")],
        )
        assert task.config.endpoints[0].key != ""

    def test_read_endpoint_defaults(self) -> None:
        """Test that ReadEndpoint has correct defaults."""
        ep = sy.http.ReadEndpoint(path="/data")
        assert ep.method == "GET"
        assert ep.headers == []
        assert ep.query_params == []
        assert ep.body == ""
        assert ep.icd is None
        assert ep.messages == []

    def test_read_config_defaults(self) -> None:
        """Test that ReadConfig has correct defaults."""
        config = sy.http.ReadConfig(
            device=uuid4(),
            rate=sy.Rate(1),
            endpoints=[],
        )
        assert config.data_saving_disabled is False
        assert config.auto_start is False
        assert config.nan_fill_enabled is False

    def test_read_task_nan_fill_enabled(self) -> None:
        """Test that the ReadTask carries nan_fill_enabled into its config."""
        task = sy.http.ReadTask(device=uuid4(), nan_fill_enabled=True)
        assert task.config.nan_fill_enabled is True

    def test_read_task_none_excluded_from_serialization(self) -> None:
        """Test that None values are excluded from serialized config."""
        task = sy.http.ReadTask(
            name="test",
            device=uuid4(),
            rate=1.0,
            endpoints=[sy.http.ReadEndpoint(path="/data")],
        )
        payload = task.to_payload()
        ep = obj(arr(payload.config, "endpoints")[0])
        assert ep["body"] == ""
        assert ep["headers"] == []
        assert ep["query_params"] == []
        assert "icd" not in ep

    def test_create_and_retrieve_read_task(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        http_server: sy.http.server.Key,
    ) -> None:
        """Test that ReadTask can be created and retrieved from the database."""
        temperature = sy.icd.FloatJSONField(name="temperature", pointer="/temperature")
        data = sy.icd.Message(
            name="Data", payload=sy.icd.JSONPayload(fields=[temperature])
        )
        ic = client.icds.create(name=random_name(), messages=[data])
        task = sy.http.ReadTask(
            name="test-http-read-task",
            device=http_server,
            rate=2.0,
            endpoints=[
                sy.http.ReadEndpoint(
                    key="ep-1",
                    method="GET",
                    path="/api/v1/data",
                    icd=ic.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=data.key,
                            bindings=[
                                sy.icd.ReadBinding(field=temperature.key, channel=1234)
                            ],
                        )
                    ],
                ),
            ],
        )
        task_targets.attach(task.config)
        created = client.tasks.create(
            rack=task_targets.rack,
            name="test-http-read-task",
            type="http_read",
            config=task.config.model_dump(exclude_none=True),
        )
        sy.http.ReadTask(created)

    def test_configure_binds_the_pointers_on_the_server(
        self, client: sy.Synnax, http_server: sy.http.server.Key
    ) -> None:
        """Should bind each read channel to its request and pointer on the server, and
        rebind a pointer to the channel of a later configure."""
        index = client.channels.create(
            name=random_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        temp, replaced = client.channels.create(
            [
                sy.Channel(
                    name=random_name(), data_type=sy.DataType.FLOAT64, index=index.key
                )
                for _ in range(2)
            ]
        )
        temperature = sy.icd.FloatJSONField(name="temperature", pointer="/temp")
        data = sy.icd.Message(
            name="Data", payload=sy.icd.JSONPayload(fields=[temperature])
        )
        ic = client.icds.create(name=random_name(), messages=[data])
        task = sy.http.ReadTask(
            name="test-http-read-task",
            device=http_server,
            endpoints=[
                sy.http.ReadEndpoint(
                    path="api/v1/data",
                    query_params=[
                        http.QueryParam(parameter="z", value="1"),
                        http.QueryParam(parameter="a", value="2"),
                    ],
                    icd=ic.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=data.key,
                            bindings=[
                                sy.icd.ReadBinding(
                                    field=temperature.key, channel=temp.key
                                )
                            ],
                        )
                    ],
                )
            ],
        )
        client.tasks.configure(task)
        server = client.http.servers.retrieve(key=http_server)
        assert server.reads == [
            sy.http.server.Read(
                key=str(temp.key),
                request=sy.http.server.ReadRequest(
                    path="/api/v1/data",
                    query=[
                        http.QueryParam(parameter="a", value="2"),
                        http.QueryParam(parameter="z", value="1"),
                    ],
                ),
                pointer="/temp",
                index=index.key,
                channel=temp.key,
            )
        ]
        task.config.endpoints[0].messages[0].bindings[0].channel = replaced.key
        client.tasks.configure(task)
        server = client.http.servers.retrieve(key=http_server)
        assert [r.channel for r in server.reads] == [replaced.key]

    def test_configure_skips_a_virtual_channel(
        self, client: sy.Synnax, http_server: sy.http.server.Key
    ) -> None:
        """Should bind no read to a virtual channel, which has no index."""
        index = client.channels.create(
            name=random_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        temp = client.channels.create(
            name=random_name(), data_type=sy.DataType.FLOAT64, index=index.key
        )
        label = client.channels.create(
            name=random_name(), data_type=sy.DataType.STRING, virtual=True
        )
        temp_field = sy.icd.FloatJSONField(name="temp", pointer="/temp")
        label_field = sy.icd.StringJSONField(name="label", pointer="/label")
        data = sy.icd.Message(
            name="Data", payload=sy.icd.JSONPayload(fields=[temp_field, label_field])
        )
        ic = client.icds.create(name=random_name(), messages=[data])
        task = sy.http.ReadTask(
            name="test-http-read-task",
            device=http_server,
            endpoints=[
                sy.http.ReadEndpoint(
                    path="/data",
                    icd=ic.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=data.key,
                            bindings=[
                                sy.icd.ReadBinding(
                                    field=temp_field.key, channel=temp.key
                                ),
                                sy.icd.ReadBinding(
                                    field=label_field.key, channel=label.key
                                ),
                            ],
                        )
                    ],
                )
            ],
        )
        client.tasks.configure(task)
        server = client.http.servers.retrieve(key=http_server)
        assert [r.channel for r in server.reads] == [temp.key]

    def test_configure_skips_an_unbound_field_and_keeps_a_stored_read(
        self, client: sy.Synnax, http_server: sy.http.server.Key
    ) -> None:
        """Should bind no read to a field with no channel, and leave a stored read
        that a later configure binds the same way."""
        index = client.channels.create(
            name=random_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        temp = client.channels.create(
            name=random_name(), data_type=sy.DataType.FLOAT64, index=index.key
        )
        temp_field = sy.icd.FloatJSONField(name="temp", pointer="/temp")
        unbound = sy.icd.FloatJSONField(name="pressure", pointer="/pressure")
        data = sy.icd.Message(
            name="Data", payload=sy.icd.JSONPayload(fields=[temp_field, unbound])
        )
        ic = client.icds.create(name=random_name(), messages=[data])
        task = sy.http.ReadTask(
            name="test-http-read-task",
            device=http_server,
            endpoints=[
                sy.http.ReadEndpoint(
                    path="/data",
                    icd=ic.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=data.key,
                            bindings=[
                                sy.icd.ReadBinding(
                                    field=temp_field.key, channel=temp.key
                                ),
                                sy.icd.ReadBinding(field=unbound.key, channel=0),
                            ],
                        )
                    ],
                )
            ],
        )
        client.tasks.configure(task)
        first = client.http.servers.retrieve(key=http_server).reads
        assert [r.channel for r in first] == [temp.key]
        client.tasks.configure(task)
        assert client.http.servers.retrieve(key=http_server).reads == first

    def test_configure_swaps_the_pointers_of_two_channels(
        self, client: sy.Synnax, http_server: sy.http.server.Key
    ) -> None:
        """Should keep both read bindings when a configure swaps their pointers."""
        index = client.channels.create(
            name=random_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        a, b = client.channels.create(
            [
                sy.Channel(
                    name=random_name(), data_type=sy.DataType.FLOAT64, index=index.key
                )
                for _ in range(2)
            ]
        )
        temp = sy.icd.FloatJSONField(name="temp", pointer="/temp")
        hum = sy.icd.FloatJSONField(name="hum", pointer="/hum")
        data = sy.icd.Message(
            name="Data", payload=sy.icd.JSONPayload(fields=[temp, hum])
        )
        ic = client.icds.create(name=random_name(), messages=[data])

        def bindings(
            temp_ch: sy.channel.Key, hum_ch: sy.channel.Key
        ) -> list[sy.icd.ReadBinding]:
            return [
                sy.icd.ReadBinding(field=temp.key, channel=temp_ch),
                sy.icd.ReadBinding(field=hum.key, channel=hum_ch),
            ]

        task = sy.http.ReadTask(
            name="test-http-read-task",
            device=http_server,
            endpoints=[
                sy.http.ReadEndpoint(
                    path="/data",
                    icd=ic.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=data.key, bindings=bindings(a.key, b.key)
                        )
                    ],
                )
            ],
        )
        client.tasks.configure(task)
        task.config.endpoints[0].messages[0].bindings = bindings(b.key, a.key)
        client.tasks.configure(task)
        server = client.http.servers.retrieve(key=http_server)
        assert {(r.pointer, r.channel) for r in server.reads} == {
            ("/temp", b.key),
            ("/hum", a.key),
        }


@pytest.mark.http
class TestHTTPWriteTask:
    """Tests for HTTP Write Task configuration and validation."""

    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "channel_binding",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "auto_start": False,
                    "endpoints": [
                        {
                            "key": "ep-1",
                            "method": "PUT",
                            "path": "/api/v1/setpoint",
                            "icd": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e01",
                            "message": {
                                "message": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e02",
                                "bindings": [
                                    {
                                        "type": "channel",
                                        "field": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e03",
                                        "channel": 5678,
                                    },
                                ],
                            },
                        },
                    ],
                },
            },
            {
                "name": "value_binding",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "auto_start": True,
                    "endpoints": [
                        {
                            "key": "ep-1",
                            "method": "PATCH",
                            "path": "/api/v1/config",
                            "icd": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e01",
                            "message": {
                                "message": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e02",
                                "bindings": [
                                    {
                                        "type": "channel",
                                        "field": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e03",
                                        "channel": 9012,
                                    },
                                    {
                                        "type": "value",
                                        "field": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e04",
                                        "value": {"type": "string", "value": "AUTO"},
                                    },
                                ],
                            },
                        },
                    ],
                },
            },
            {
                "name": "no_message",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "auto_start": False,
                    "endpoints": [
                        {"key": "ep-1", "method": "POST", "path": "/api/v1/control"},
                    ],
                },
            },
        ],
    )
    def test_parse_http_write_task(self, test_data: dict[str, object]) -> None:
        """Test that WriteConfig can parse various endpoint configurations."""
        sy.http.WriteConfig.model_validate(test_data["data"])

    def test_write_endpoint_auto_key_generation(self) -> None:
        """Test that the WriteTask assigns keys to endpoints missing one."""
        task = sy.http.WriteTask(
            name="test",
            device=uuid4(),
            endpoints=[sy.http.WriteEndpoint(path="/api/v1/control")],
        )
        assert task.config.endpoints[0].key != ""

    def test_write_endpoint_defaults(self) -> None:
        """Test that WriteEndpoint has correct defaults."""
        ep = sy.http.WriteEndpoint(path="/control")
        assert ep.disabled is False
        assert ep.method == "POST"
        assert ep.headers == []
        assert ep.query_params == []
        assert ep.icd is None
        assert ep.message is None

    def test_write_task_none_excluded_from_serialization(self) -> None:
        """Test that None values are excluded from serialized config."""
        task = sy.http.WriteTask(
            name="test",
            device=uuid4(),
            endpoints=[sy.http.WriteEndpoint(path="/control")],
        )
        payload = task.to_payload()
        ep = obj(arr(payload.config, "endpoints")[0])
        assert ep["headers"] == []
        assert ep["query_params"] == []
        assert "icd" not in ep
        assert "message" not in ep

    def test_create_and_retrieve_write_task(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        http_server: sy.http.server.Key,
    ) -> None:
        """Test that WriteTask can be created and retrieved from the database."""
        task = sy.http.WriteTask(
            name="test-http-write-task",
            device=http_server,
            endpoints=[
                sy.http.WriteEndpoint(
                    key="ep-1", method="PUT", path="/api/v1/setpoint"
                ),
            ],
        )
        task_targets.attach(task.config)
        created = client.tasks.create(
            rack=task_targets.rack,
            name="test-http-write-task",
            type="http_write",
            config=task.config.model_dump(exclude_none=True),
        )
        sy.http.WriteTask(created)

    def test_write_task_serialization_round_trip(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        http_server: sy.http.server.Key,
    ) -> None:
        """Test that task can be serialized and deserialized correctly."""
        value = sy.icd.FloatJSONField(name="value", pointer="/value")
        source = sy.icd.StringJSONField(name="source", pointer="/source")
        message = sy.icd.Message(
            name="PUT /api/v1/setpoint",
            payload=sy.icd.JSONPayload(fields=[value, source]),
        )
        ic = client.icds.create(name=random_name(), messages=[message])
        original = sy.http.WriteTask(
            name="test-round-trip",
            device=http_server,
            endpoints=[
                sy.http.WriteEndpoint(
                    key="ep-1",
                    method="PUT",
                    path="/api/v1/setpoint",
                    icd=ic.key,
                    message=sy.icd.WriteMessage(
                        message=message.key,
                        bindings=[
                            sy.icd.ChannelWriteBinding(field=value.key, channel=5678),
                            sy.icd.ValueWriteBinding(
                                field=source.key,
                                value=sy.icd.StringWriteValue(value="python"),
                            ),
                        ],
                    ),
                ),
            ],
        )
        task_targets.attach(original.config)
        created = client.tasks.create(
            rack=task_targets.rack,
            name="test-round-trip",
            type="http_write",
            config=original.config.model_dump(exclude_none=True),
        )
        retrieved = sy.http.WriteTask(created)
        assert retrieved.config.device == original.config.device
        assert len(retrieved.config.endpoints) == len(original.config.endpoints)
        orig_ep = original.config.endpoints[0]
        retr_ep = retrieved.config.endpoints[0]
        assert retr_ep.key == orig_ep.key
        assert retr_ep.method == orig_ep.method
        assert retr_ep.path == orig_ep.path
        assert retr_ep.icd == orig_ep.icd
        assert retr_ep.message == orig_ep.message

    def test_configure_binds_the_requests_on_the_server(
        self, client: sy.Synnax, http_server: sy.http.server.Key
    ) -> None:
        """Should bind each command channel of each enabled endpoint to its request on
        the server."""
        cmd = client.channels.create(
            name=random_name(), data_type=sy.DataType.FLOAT64, virtual=True
        )
        value = sy.icd.FloatJSONField(name="value", pointer="/value")
        mode = sy.icd.StringJSONField(name="mode", pointer="/mode")
        message = sy.icd.Message(
            name="PUT /api/v1/setpoint",
            payload=sy.icd.JSONPayload(fields=[value, mode]),
        )
        ic = client.icds.create(name=random_name(), messages=[message])

        def endpoint(path: str, *, disabled: bool = False) -> sy.http.WriteEndpoint:
            return sy.http.WriteEndpoint(
                method="PUT",
                path=path,
                disabled=disabled,
                icd=ic.key,
                message=sy.icd.WriteMessage(
                    message=message.key,
                    bindings=[
                        sy.icd.ChannelWriteBinding(field=value.key, channel=cmd.key),
                        sy.icd.ValueWriteBinding(
                            field=mode.key, value=sy.icd.StringWriteValue(value="AUTO")
                        ),
                    ],
                ),
            )

        task = sy.http.WriteTask(
            name="test-http-write-task",
            device=http_server,
            endpoints=[
                endpoint("/api/v1/setpoint"),
                endpoint("/api/v1/off", disabled=True),
            ],
        )
        client.tasks.configure(task)
        server = client.http.servers.retrieve(key=http_server)
        assert server.writes == [
            sy.http.server.Write(
                key=str(cmd.key),
                request=sy.http.server.Request(method="PUT", path="/api/v1/setpoint"),
                channel=cmd.key,
                field=value.key,
            )
        ]
        replaced = client.channels.create(
            name=random_name(), data_type=sy.DataType.FLOAT64, virtual=True
        )
        msg = task.config.endpoints[0].message
        assert msg is not None
        binding = msg.bindings[0]
        assert isinstance(binding, sy.icd.ChannelWriteBinding)
        binding.channel = replaced.key
        client.tasks.configure(task)
        server = client.http.servers.retrieve(key=http_server)
        assert [w.channel for w in server.writes] == [replaced.key]


class TestHTTPRequestRows:
    """Tests for the header and query parameter rows of a request."""

    def test_rejects_a_header_with_no_name(self) -> None:
        """Should reject a header row with no name."""
        with pytest.raises(ValidationError):
            http.Header(name="", value="json")

    def test_rejects_a_query_parameter_with_no_name(self) -> None:
        """Should reject a query parameter row with no name."""
        with pytest.raises(ValidationError):
            http.QueryParam(parameter="", value="1")


@pytest.mark.http
class TestHTTPServerResource:
    """Tests for the typed HTTP server resource."""

    KEY = UUID("11111111-1111-4111-8111-111111111111")
    SERVER: ClassVar[dict[str, Any]] = {
        "rack": 1,
        "name": "Weather API",
        "address": {"host": "api.example.com"},
    }

    def test_applies_the_defaults(self) -> None:
        """Should parse a server and fill in its defaults."""
        server = sy.http.server.Server.model_validate(self.SERVER)
        assert isinstance(server.transport, sy.tls.TLSTransport)
        assert isinstance(server.transport.server_trust, sy.tls.SystemRootsServerTrust)
        assert server.address.port is None
        assert server.base_path == ""
        assert server.timeout == sy.TimeSpan.SECOND
        assert server.max_concurrent_requests == 6
        assert isinstance(server.auth, sy.http.server.NoneAuth)
        assert server.health_check.method == "GET"
        assert server.health_check.response is None
        assert server.reads == []
        assert server.writes == []

    def test_parses_bindings(self) -> None:
        """Should parse reads and writes with the defaults of their requests."""
        server = sy.http.server.Server.model_validate(
            {
                **self.SERVER,
                "reads": [
                    {
                        "request": {"path": "/now"},
                        "pointer": "/t",
                        "index": 1,
                        "channel": 2,
                    }
                ],
                "writes": [{"request": {"path": "/valve"}, "channel": 3}],
            }
        )
        assert server.reads[0].request.method == "GET"
        assert server.reads[0].request.query == []
        assert server.writes[0].request.method == "POST"

    def test_builds_a_set_action(self) -> None:
        """Should build a set action from the package exports."""
        action = sy.http.server.set(
            sy.http.server.SetPayload(path=["name"], value="Other API")
        )
        assert isinstance(action, sy.http.server.SetAction)
        assert action.set.path == ["name"]
        assert action.set.value == "Other API"

    def test_builds_a_move_action(self) -> None:
        """Should build a move action that names a binding by its key."""
        action = sy.http.server.move(
            sy.http.server.MovePayload(path=["reads"], key="temp")
        )
        assert action.move.key == "temp"

    def test_gives_each_binding_a_key(self) -> None:
        """Should give each binding its own key when it has none."""
        server = sy.http.server.Server.model_validate(
            {
                **self.SERVER,
                "reads": [{"request": {}, "index": 1, "channel": 2}],
                "writes": [{"request": {}, "channel": 3}],
            }
        )
        assert server.reads[0].key != ""
        assert server.reads[0].key != server.writes[0].key

    def test_parses_secret_credentials(self) -> None:
        """Should parse an API key auth that names its key by secret."""
        key = uuid4()
        server = sy.http.server.Server.model_validate(
            {
                **self.SERVER,
                "auth": {"type": "api_key_header", "key": key, "header": "X-Key"},
            }
        )
        assert isinstance(server.auth, sy.http.server.APIKeyHeaderAuth)
        assert server.auth.key == key
        assert server.auth.header == "X-Key"

    @pytest.mark.parametrize(
        "change",
        [
            {"transport": {"type": "ftp"}},
            {"address": {"host": "api.example.com", "port": 0}},
            {"timeout": 9 * sy.TimeSpan.MILLISECOND},
            {"max_concurrent_requests": 0},
            {"max_concurrent_requests": 65},
            {"reads": [{"request": {}, "index": 0, "channel": 2}]},
            {"writes": [{"request": {}, "channel": 0}]},
            {"auth": {"type": "bearer", "token": "plaintext"}},
            {"auth": {"type": "oauth"}},
        ],
    )
    def test_rejects_an_invalid_server(self, change: dict[str, Any]) -> None:
        """Should reject an unknown transport, a zero port, a timeout under 10 ms, a
        request cap out of range, a binding with no channel, a plaintext token, and an
        unknown auth type."""
        with pytest.raises(ValidationError):
            sy.http.server.Server.model_validate({**self.SERVER, **change})

    def test_resource_id(self) -> None:
        """Should name the server by its key under the http_server type."""
        assert sy.http.server.resource_id(self.KEY).type == "http_server"
        assert sy.http.server.resource_id(self.KEY).key == str(self.KEY)
