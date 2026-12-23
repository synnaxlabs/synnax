#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import pathlib
from typing import Any, ClassVar
from uuid import UUID, uuid4

import pytest
from pydantic import BaseModel, ValidationError

import synnax as sy
from freighter import Empty
from freighter.mock import MockUnaryClient
from synnax.http import bindings
from synnax.http.server.actions_gen import InsertAction
from synnax.http.server.types_gen import RetrieveResponse as ServerRetrieveResponse
from synnax.icd.types_gen import RetrieveResponse as ICDRetrieveResponse
from synnax.util import DispatchRequest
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


def create_indexed(
    client: sy.Synnax, count: int
) -> tuple[sy.Channel, list[sy.Channel]]:
    """Creates an index channel and count float64 channels on it."""
    index = client.channels.create(
        name=random_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
    )
    channels = client.channels.create(
        [
            sy.Channel(
                name=random_name(), data_type=sy.DataType.FLOAT64, index=index.key
            )
            for _ in range(count)
        ]
    )
    return index, channels


def string_value(field: sy.icd.FieldKey, value: str) -> sy.icd.ValueWriteBinding:
    """Returns the binding that gives field the string value."""
    return sy.icd.ValueWriteBinding(
        field=field, value=sy.icd.StringWriteValue(value=value)
    )


def request_message(
    method: http.Method = "GET",
    path: str = "/data",
    *,
    parameters: list[sy.icd.HTTPParameter] | None = None,
    replies: list[sy.icd.MessageKey] | None = None,
    payload: sy.icd.Payload | None = None,
) -> sy.icd.Message:
    """Returns an ICD message that an HTTP task sends as a request, with no body when
    payload is None."""
    return sy.icd.Message(
        name=f"{method} {path}",
        payload=payload if payload is not None else sy.icd.TextPayload(),
        replies=replies if replies is not None else [],
        http=sy.icd.HTTPRequest(
            method=method,
            path=path,
            parameters=parameters if parameters is not None else [],
        ),
    )


def create_read_task(
    client: sy.Synnax,
    server: sy.http.server.Key,
    bindings: list[tuple[sy.icd.JSONField, sy.channel.Key]],
    *,
    path: str = "/data",
    query: dict[str, str] | None = None,
) -> sy.http.ReadTask:
    """Creates an ICD with a GET request and one reply that holds the bound fields, and
    a read task of one endpoint that sends the request and binds each field of the
    reply to its channel. Each query parameter is open, and the endpoint gives its
    value."""
    reply = sy.icd.Message(
        name=f"GET {path} response",
        payload=sy.icd.JSONPayload(fields=[f for f, _ in bindings]),
    )
    values = query if query is not None else {}
    parameters = [sy.icd.HTTPParameter(name=n, location="query") for n in values]
    request = request_message(path=path, parameters=parameters, replies=[reply.key])
    ic = client.icds.create(name=random_name(), messages=[request, reply])
    return sy.http.ReadTask(
        name="test-http-read-task",
        device=server,
        endpoints=[
            sy.http.ReadEndpoint(
                icd=ic.key,
                request=sy.icd.WriteMessage(
                    message=request.key,
                    bindings=[string_value(p.key, values[p.name]) for p in parameters],
                ),
                messages=[
                    sy.icd.ReadMessage(
                        message=reply.key,
                        bindings=[
                            sy.icd.ReadBinding(field=f.key, channel=ch)
                            for f, ch in bindings
                        ],
                    )
                ],
            )
        ],
    )


@pytest.mark.http
class TestHTTPReadTask:
    """Tests for HTTP Read Task configuration and validation."""

    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "draft_endpoint",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "rate": 1.0,
                    "data_saving_disabled": False,
                    "auto_start": False,
                    "endpoints": [{"key": "ep-1"}],
                },
            },
            {
                "name": "endpoint_with_request_and_reply",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "rate": 5.0,
                    "data_saving_disabled": True,
                    "auto_start": True,
                    "endpoints": [
                        {
                            "key": "ep-2",
                            "icd": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e01",
                            "request": {
                                "message": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e02",
                                "bindings": [
                                    {
                                        "type": "value",
                                        "field": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e03",
                                        "value": {"type": "string", "value": "2.0"},
                                    },
                                ],
                            },
                            "messages": [
                                {
                                    "message": "6b0a4a52-3f0e-4d8e-9a43-2f1c0b7d5e04",
                                    "bindings": [
                                        {
                                            "field": "6b0a4a52-3f0e-4d8e-9a43-"
                                            "2f1c0b7d5e05",
                                            "channel": 1234,
                                        }
                                    ],
                                },
                            ],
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
                    "endpoints": [{"key": "ep-1"}, {"key": "ep-2", "disabled": True}],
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
            endpoints=[sy.http.ReadEndpoint()],
        )
        assert task.config.endpoints[0].key != ""

    def test_read_endpoint_defaults(self) -> None:
        """Test that ReadEndpoint has correct defaults."""
        ep = sy.http.ReadEndpoint()
        assert ep.disabled is False
        assert ep.icd is None
        assert ep.request is None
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
            endpoints=[sy.http.ReadEndpoint()],
        )
        payload = task.to_payload()
        ep = obj(arr(payload.config, "endpoints")[0])
        assert ep["messages"] == []
        assert "icd" not in ep
        assert "request" not in ep

    def test_create_and_retrieve_read_task(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        http_server: sy.http.server.Key,
    ) -> None:
        """Test that ReadTask can be created and retrieved from the database."""
        temperature = sy.icd.FloatJSONField(name="temperature", pointer="/temperature")
        data = sy.icd.Message(
            name="GET /api/v1/data response",
            payload=sy.icd.JSONPayload(fields=[temperature]),
        )
        request = request_message(path="/api/v1/data", replies=[data.key])
        ic = client.icds.create(name=random_name(), messages=[request, data])
        task = sy.http.ReadTask(
            name="test-http-read-task",
            device=http_server,
            rate=2.0,
            endpoints=[
                sy.http.ReadEndpoint(
                    key="ep-1",
                    icd=ic.key,
                    request=sy.icd.WriteMessage(message=request.key),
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
        _, (temp, replaced) = create_indexed(client, 2)
        temperature = sy.icd.FloatJSONField(name="temperature", pointer="/temp")
        task = create_read_task(
            client,
            http_server,
            [(temperature, temp.key)],
            path="api/v1/data",
            query={"z": "1", "a": "2"},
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
                channel=temp.key,
            )
        ]
        task.config.endpoints[0].messages[0].bindings[0].channel = replaced.key
        client.tasks.configure(task)
        server = client.http.servers.retrieve(key=http_server)
        assert [r.channel for r in server.reads] == [replaced.key]

    def test_configure_rebinds_a_channel_from_a_stale_server(
        self,
        client: sy.Synnax,
        http_server: sy.http.server.Key,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should move the binding of a channel to the pointer of a configure that read
        the server before another configure bound the channel."""
        _, (temp,) = create_indexed(client, 1)
        stale = client.http.servers.retrieve(key=http_server)
        first = create_read_task(
            client,
            http_server,
            [(sy.icd.FloatJSONField(name="temp", pointer="/a"), temp.key)],
        )
        second = create_read_task(
            client,
            http_server,
            [(sy.icd.FloatJSONField(name="temp", pointer="/b"), temp.key)],
        )
        client.tasks.configure(first)
        monkeypatch.setattr(sy.http.server.Client, "retrieve", lambda *_, **__: stale)
        client.tasks.configure(second)
        monkeypatch.undo()
        server = client.http.servers.retrieve(key=http_server)
        assert [r.pointer for r in server.reads] == ["/b"]

    def test_configure_binds_a_virtual_channel(
        self, client: sy.Synnax, http_server: sy.http.server.Key
    ) -> None:
        """Should bind a read to a virtual channel as to a stored one."""
        _, (temp,) = create_indexed(client, 1)
        label = client.channels.create(
            name=random_name(), data_type=sy.DataType.STRING, virtual=True
        )
        task = create_read_task(
            client,
            http_server,
            [
                (sy.icd.FloatJSONField(name="temp", pointer="/temp"), temp.key),
                (sy.icd.StringJSONField(name="label", pointer="/label"), label.key),
            ],
        )
        client.tasks.configure(task)
        server = client.http.servers.retrieve(key=http_server)
        assert {r.pointer: r.channel for r in server.reads} == {
            "/temp": temp.key,
            "/label": label.key,
        }

    def test_configure_skips_an_unbound_field_and_keeps_a_stored_read(
        self, client: sy.Synnax, http_server: sy.http.server.Key
    ) -> None:
        """Should bind no read to a field with no channel, and leave a stored read
        that a later configure binds the same way."""
        _, (temp,) = create_indexed(client, 1)
        task = create_read_task(
            client,
            http_server,
            [
                (sy.icd.FloatJSONField(name="temp", pointer="/temp"), temp.key),
                (sy.icd.FloatJSONField(name="pressure", pointer="/pressure"), 0),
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
        _, (a, b) = create_indexed(client, 2)
        task = create_read_task(
            client,
            http_server,
            [
                (sy.icd.FloatJSONField(name="temp", pointer="/temp"), a.key),
                (sy.icd.FloatJSONField(name="hum", pointer="/hum"), b.key),
            ],
        )
        client.tasks.configure(task)
        temp, hum = task.config.endpoints[0].messages[0].bindings
        temp.channel, hum.channel = b.key, a.key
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
                    "endpoints": [{"key": "ep-1"}],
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
            endpoints=[sy.http.WriteEndpoint()],
        )
        assert task.config.endpoints[0].key != ""

    def test_write_endpoint_defaults(self) -> None:
        """Test that WriteEndpoint has correct defaults."""
        ep = sy.http.WriteEndpoint()
        assert ep.disabled is False
        assert ep.icd is None
        assert ep.message is None

    def test_write_task_none_excluded_from_serialization(self) -> None:
        """Test that None values are excluded from serialized config."""
        task = sy.http.WriteTask(
            name="test",
            device=uuid4(),
            endpoints=[sy.http.WriteEndpoint()],
        )
        payload = task.to_payload()
        ep = obj(arr(payload.config, "endpoints")[0])
        assert ep["disabled"] is False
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
                sy.http.WriteEndpoint(key="ep-1"),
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
        message = request_message(
            "PUT",
            "/api/v1/setpoint",
            payload=sy.icd.JSONPayload(fields=[value, source]),
        )
        ic = client.icds.create(name=random_name(), messages=[message])
        original = sy.http.WriteTask(
            name="test-round-trip",
            device=http_server,
            endpoints=[
                sy.http.WriteEndpoint(
                    key="ep-1",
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

        def message(path: str) -> sy.icd.Message:
            return request_message(
                "PUT",
                path,
                payload=sy.icd.JSONPayload(
                    fields=[
                        sy.icd.FloatJSONField(name="value", pointer="/value"),
                        sy.icd.StringJSONField(name="mode", pointer="/mode"),
                    ]
                ),
            )

        setpoint, off = message("/api/v1/setpoint"), message("/api/v1/off")
        ic = client.icds.create(name=random_name(), messages=[setpoint, off])

        def endpoint(
            msg: sy.icd.Message, *, disabled: bool = False
        ) -> sy.http.WriteEndpoint:
            assert isinstance(msg.payload, sy.icd.JSONPayload)
            value, mode = msg.payload.fields
            return sy.http.WriteEndpoint(
                disabled=disabled,
                icd=ic.key,
                message=sy.icd.WriteMessage(
                    message=msg.key,
                    bindings=[
                        sy.icd.ChannelWriteBinding(field=value.key, channel=cmd.key),
                        string_value(mode.key, "AUTO"),
                    ],
                ),
            )

        task = sy.http.WriteTask(
            name="test-http-write-task",
            device=http_server,
            endpoints=[endpoint(setpoint), endpoint(off, disabled=True)],
        )
        client.tasks.configure(task)
        assert isinstance(setpoint.payload, sy.icd.JSONPayload)
        setpoint_value = setpoint.payload.fields[0]
        server = client.http.servers.retrieve(key=http_server)
        assert server.writes == [
            sy.http.server.Write(
                key=str(cmd.key),
                request=sy.http.server.Request(method="PUT", path="/api/v1/setpoint"),
                channel=cmd.key,
                field=setpoint_value.key,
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


_REQUESTS = json.loads(
    (
        pathlib.Path(__file__).parents[3] / "core/testdata/httprequest/vectors.json"
    ).read_text(encoding="utf-8")
)
"""The HTTP requests that the Core, the Driver, and the Console also fill."""


class TestHTTPRequestFill:
    """Tests for the path and the query that the client fills for an HTTP request."""

    @pytest.mark.parametrize(
        "case", _REQUESTS["cases"], ids=[c["name"] for c in _REQUESTS["cases"]]
    )
    def test_fills_shared_vectors(self, case: dict[str, Any]) -> None:
        """Should fill the path and send the query parameters of each request as the
        Core, the Driver, and the Console do."""
        parameters = [
            sy.icd.HTTPParameter(
                name=p["name"], location=p["location"], default=p.get("default")
            )
            for p in case["parameters"]
        ]
        bound = [
            string_value(param.key, p["value"])
            for param, p in zip(parameters, case["parameters"], strict=True)
            if "value" in p
        ]
        sent = bindings._sent(
            request_message("GET", case["path"], parameters=parameters), bound
        )
        assert sent is not None
        _, path, query = sent
        assert path == case["expected"]["path"]
        assert sorted((q.parameter, q.value) for q in query) == sorted(
            (q["parameter"], q["value"]) for q in case["expected"]["query"]
        )


class TestHTTPServerBindings:
    """Tests for the server bindings that a configure derives from the ICD request of
    each endpoint."""

    KEY = UUID("22222222-2222-4222-8222-222222222222")

    def bind(
        self,
        ic: sy.icd.ICD,
        *,
        reads: list[sy.http.ReadEndpoint] | None = None,
        writes: list[sy.http.WriteEndpoint] | None = None,
    ) -> list[sy.http.server.Read | sy.http.server.Write]:
        """Binds the endpoints with a client that serves ic and an empty server, and
        returns each binding that the client inserts."""
        server = sy.http.server.Server(
            key=self.KEY, rack=1, name="API", address=net.Address(host="example.com")
        )
        responses: list[BaseModel] = [ServerRetrieveResponse(servers=[server])]
        responses += [ICDRetrieveResponse(icds=[ic])] * (bool(reads) + bool(writes))
        client = MockUnaryClient(responses=[*responses, Empty()])
        bindings.write(client, self.KEY, reads=reads or [], writes=writes or [])
        inserted: list[sy.http.server.Read | sy.http.server.Write] = []
        for req in client.requests:
            if not isinstance(req, DispatchRequest):
                continue
            for action in req.actions:
                if not isinstance(action, InsertAction):
                    continue
                binding_t = (
                    sy.http.server.Read
                    if action.insert.path == ["reads"]
                    else sy.http.server.Write
                )
                inserted.append(binding_t.model_validate(action.insert.value))
        return inserted

    def test_reads_the_request_from_the_icd_message(self) -> None:
        """Should bind a read to the method, the path with each path parameter filled
        in, and the query parameters of its request message, each with the value of
        its binding or its default. It leaves out a header and a parameter with no
        value."""
        temp = sy.icd.FloatJSONField(name="temp", pointer="/temp")
        reply = sy.icd.Message(
            name="POST /units/{unit} response",
            payload=sy.icd.JSONPayload(fields=[temp]),
        )
        unit = sy.icd.HTTPParameter(name="unit", location="path")
        given = sy.icd.HTTPParameter(name="scale", location="query", default="1")
        default = sy.icd.HTTPParameter(name="units", location="query", default="SI")
        open_ = sy.icd.HTTPParameter(name="page", location="query")
        header = sy.icd.HTTPParameter(name="X-Unit", location="header", default="a")
        request = request_message(
            "POST",
            "/units/{unit}/{other}",
            parameters=[unit, given, default, open_, header],
            replies=[reply.key],
        )
        ic = sy.icd.ICD(name="API", messages=[request, reply])
        ep = sy.http.ReadEndpoint(
            icd=ic.key,
            request=sy.icd.WriteMessage(
                message=request.key,
                bindings=[
                    string_value(unit.key, "pump 7/a%"),
                    string_value(given.key, "2"),
                ],
            ),
            messages=[
                sy.icd.ReadMessage(
                    message=reply.key,
                    bindings=[sy.icd.ReadBinding(field=temp.key, channel=5)],
                )
            ],
        )
        assert self.bind(ic, reads=[ep]) == [
            sy.http.server.Read(
                key="5",
                request=sy.http.server.ReadRequest(
                    method="POST",
                    path="/units/pump%207%2Fa%25/{other}",
                    query=[
                        http.QueryParam(parameter="scale", value="2"),
                        http.QueryParam(parameter="units", value="SI"),
                    ],
                ),
                pointer="/temp",
                channel=5,
            )
        ]

    def test_binds_no_read_of_a_request_with_no_http_part(self) -> None:
        """Should bind no read when the request message has no HTTP part, or when the
        endpoint has no request."""
        temp = sy.icd.FloatJSONField(name="temp", pointer="/temp")
        reply = sy.icd.Message(name="reply", payload=sy.icd.JSONPayload(fields=[temp]))
        request = sy.icd.Message(name="request", payload=sy.icd.TextPayload())
        ic = sy.icd.ICD(name="API", messages=[request, reply])
        read = sy.icd.ReadMessage(
            message=reply.key,
            bindings=[sy.icd.ReadBinding(field=temp.key, channel=5)],
        )
        endpoints = [
            sy.http.ReadEndpoint(
                icd=ic.key,
                request=sy.icd.WriteMessage(message=request.key),
                messages=[read],
            ),
            sy.http.ReadEndpoint(icd=ic.key, messages=[read]),
        ]
        assert self.bind(ic, reads=endpoints) == []

    def test_writes_the_request_from_the_icd_message(self) -> None:
        """Should bind a write to the method, the path, and the query parameters of
        its message, and bind no write of a disabled endpoint."""
        value = sy.icd.FloatJSONField(name="value", pointer="/value")
        mode = sy.icd.HTTPParameter(name="mode", location="query")
        message = request_message(
            "PUT",
            "/valve",
            parameters=[mode],
            payload=sy.icd.JSONPayload(fields=[value]),
        )
        ic = sy.icd.ICD(name="API", messages=[message])

        def endpoint(channel: int, disabled: bool) -> sy.http.WriteEndpoint:
            return sy.http.WriteEndpoint(
                disabled=disabled,
                icd=ic.key,
                message=sy.icd.WriteMessage(
                    message=message.key,
                    bindings=[
                        sy.icd.ChannelWriteBinding(field=value.key, channel=channel),
                        string_value(mode.key, "auto"),
                    ],
                ),
            )

        assert self.bind(ic, writes=[endpoint(3, False), endpoint(4, True)]) == [
            sy.http.server.Write(
                key="3",
                request=sy.http.server.Request(
                    method="PUT",
                    path="/valve",
                    query=[http.QueryParam(parameter="mode", value="auto")],
                ),
                channel=3,
                field=value.key,
            )
        ]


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
        assert isinstance(server.auth, sy.http.auth.NoneAuth)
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
                "reads": [{"request": {}, "channel": 2}],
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
        assert isinstance(server.auth, sy.http.auth.APIKeyHeaderAuth)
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
            {"reads": [{"request": {}, "channel": 0}]},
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
