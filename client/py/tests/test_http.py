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
            name=random_name(),
            address=net.Address(host="127.0.0.1", port=8080),
        )
    ).key


def create_stored(client: sy.Synnax, count: int) -> list[sy.Channel]:
    """Creates count float64 channels."""
    return client.channels.create(
        [
            sy.Channel(name=random_name(), data_type=sy.DataType.FLOAT64)
            for _ in range(count)
        ]
    )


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
        name=f"test-http-read-task {uuid4()}",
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
        task_targets.assert_round_trip(task, "test-http-read-task")

    def test_configure_makes_the_channels_that_a_script_leaves_out(
        self, client: sy.Synnax, http_server: sy.http.server.Key
    ) -> None:
        """Should keep the channel of a bound field, and give a field with no channel
        a new one named after the path and the field."""
        (temp,) = create_stored(client, 1)
        task = create_read_task(
            client,
            http_server,
            [
                (sy.icd.FloatJSONField(name="temp", pointer="/temp"), temp.key),
                (sy.icd.FloatJSONField(name="pressure", pointer="/pressure"), 0),
            ],
            path="/tank/1",
        )
        client.tasks.configure(task)
        bound, made = task.config.endpoints[0].messages[0].bindings
        assert bound.channel == temp.key
        assert client.channels.retrieve(made.channel).name.endswith("_tank_1_pressure")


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
        task_targets.assert_round_trip(task, "test-http-write-task")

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
        task_targets.assert_round_trip(original, "test-round-trip")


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

    def test_builds_a_set_action(self) -> None:
        """Should build a set action from the package exports."""
        action = sy.http.server.set(
            sy.http.server.SetPayload(path=["name"], value="Other API")
        )
        assert isinstance(action, sy.http.server.SetAction)
        assert action.set.path == ["name"]
        assert action.set.value == "Other API"

    def test_builds_a_move_action(self) -> None:
        """Should build a move action that names an entry by its key."""
        action = sy.http.server.move(
            sy.http.server.MovePayload(path=["health_check", "headers"], key="temp")
        )
        assert action.move.key == "temp"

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

    @pytest.mark.parametrize("password", [uuid4(), None])
    def test_round_trips_digest_login(self, password: UUID | None) -> None:
        """Should keep a Digest login through JSON, with and without a password."""
        server = sy.http.server.Server.model_validate(
            {
                **self.SERVER,
                "auth": {"type": "digest", "username": "admin", "password": password},
            }
        )
        assert server.auth == sy.http.auth.DigestAuth(
            username="admin", password=password
        )
        decoded = sy.http.server.Server.model_validate_json(server.model_dump_json())
        assert decoded.auth == server.auth

    def test_refuses_nil_digest_password(self) -> None:
        """Should refuse a Digest login whose password is the nil key."""
        with pytest.raises(ValidationError, match="password"):
            sy.http.auth.DigestAuth(username="admin", password=UUID(int=0))

    @pytest.mark.parametrize(
        "change",
        [
            {"transport": {"type": "ftp"}},
            {"address": {"host": "api.example.com", "port": 0}},
            {"timeout": 9 * sy.TimeSpan.MILLISECOND},
            {"max_concurrent_requests": 0},
            {"max_concurrent_requests": 65},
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
