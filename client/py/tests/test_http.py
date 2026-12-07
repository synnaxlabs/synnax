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
from x import http
from x.strings import random_name


@pytest.mark.http
class TestHTTPReadTask:
    """Tests for HTTP Read Task configuration and validation."""

    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "basic_get_endpoint",
                "data": {
                    "device": "http-device-key",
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
                    "device": "http-device-key",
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
                    "device": "http-device-key",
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
                    "device": "http-device-key",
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

    def test_read_task_auto_key_generation(self) -> None:
        """Test that the ReadTask assigns keys to endpoints missing one."""
        task = sy.http.ReadTask(
            name="test",
            device="dev-key",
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
            device="dev-key",
            rate=sy.Rate(1),
            endpoints=[],
        )
        assert config.data_saving_disabled is False
        assert config.auto_start is False
        assert config.nan_fill_enabled is False

    def test_read_task_nan_fill_enabled(self) -> None:
        """Test that the ReadTask carries nan_fill_enabled into its config."""
        task = sy.http.ReadTask(device="dev-key", nan_fill_enabled=True)
        assert task.config.nan_fill_enabled is True

    def test_read_task_none_excluded_from_serialization(self) -> None:
        """Test that None values are excluded from serialized config."""
        task = sy.http.ReadTask(
            name="test",
            device="dev-key",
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
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Test that ReadTask can be created and retrieved from the database."""
        temperature = sy.icd.FloatJSONField(name="temperature", pointer="/temperature")
        data = sy.icd.Message(
            name="Data", payload=sy.icd.JSONPayload(fields=[temperature])
        )
        ic = client.icds.create(name=random_name(), messages=[data])
        task = sy.http.ReadTask(
            name="test-http-read-task",
            device="some-device-key",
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


@pytest.mark.http
class TestHTTPWriteTask:
    """Tests for HTTP Write Task configuration and validation."""

    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "channel_binding",
                "data": {
                    "device": "http-device-key",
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
                    "device": "http-device-key",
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
                    "device": "http-device-key",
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
            device="dev-key",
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
            device="dev-key",
            endpoints=[sy.http.WriteEndpoint(path="/control")],
        )
        payload = task.to_payload()
        ep = obj(arr(payload.config, "endpoints")[0])
        assert ep["headers"] == []
        assert ep["query_params"] == []
        assert "icd" not in ep
        assert "message" not in ep

    def test_create_and_retrieve_write_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Test that WriteTask can be created and retrieved from the database."""
        task = sy.http.WriteTask(
            name="test-http-write-task",
            device="some-device-key",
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
        self, client: sy.Synnax, task_targets: TaskTargets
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
            device="some-device-key",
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


@pytest.mark.http
class TestHTTPDevice:
    """Tests for HTTP Device configuration."""

    def test_device_defaults(self) -> None:
        """Test that Device has correct defaults."""
        dev = sy.http.Device(name="Test Device", rack=1, host="127.0.0.1:8080")
        assert dev.location == "127.0.0.1:8080"
        assert dev.make == "http"
        assert dev.model == "HTTP server"
        assert dev.configured is True
        assert dev.key != ""
        props = dev.properties
        assert props["secure"] is True
        assert props["verify_ssl"] is True
        assert props["timeout_ms"] == 100
        assert props["max_concurrent_requests"] == 6
        assert props["auth"] == {"type": "none"}
        assert props["version"] == 1

    def test_device_custom_config(self) -> None:
        """Test that Device accepts custom configuration."""
        dev = sy.http.Device(
            rack=1,
            host="192.168.1.100:9090",
            secure=False,
            timeout_ms=5000,
            max_concurrent_requests=2,
            verify_ssl=False,
            auth={"type": "bearer", "token": "my-token"},
            name="My Server",
        )
        assert dev.location == "192.168.1.100:9090"
        assert dev.name == "My Server"
        props = dev.properties
        assert props["secure"] is False
        assert props["timeout_ms"] == 5000
        assert props["max_concurrent_requests"] == 2
        assert props["verify_ssl"] is False
        auth = obj(props, "auth")
        assert auth["type"] == "bearer"
        assert auth["token"] == "my-token"

    @pytest.mark.parametrize("value", [0, -1])
    def test_device_rejects_non_positive_max_concurrent_requests(
        self, value: int
    ) -> None:
        """Test that Device rejects a max_concurrent_requests below 1."""
        with pytest.raises(
            ValueError, match="max_concurrent_requests must be at least 1"
        ):
            sy.http.Device(host="127.0.0.1:8080", max_concurrent_requests=value)

    def test_device_basic_auth(self) -> None:
        """Test device with basic authentication."""
        dev = sy.http.Device(
            name="Test Device",
            rack=1,
            host="localhost:8080",
            auth={"type": "basic", "username": "admin", "password": "secret"},
        )
        auth = obj(dev.properties, "auth")
        assert auth["type"] == "basic"
        assert auth["username"] == "admin"
        assert auth["password"] == "secret"

    def test_device_api_key_header_auth(self) -> None:
        """Test device with API key in header."""
        dev = sy.http.Device(
            name="Test Device",
            rack=1,
            host="localhost:8080",
            auth={
                "type": "api_key",
                "send_as": "header",
                "header": "X-API-Key",
                "key": "abc123",
            },
        )
        auth = obj(dev.properties, "auth")
        assert auth["type"] == "api_key"
        assert auth["send_as"] == "header"
        assert auth["header"] == "X-API-Key"
        assert auth["key"] == "abc123"

    def test_device_api_key_query_param_auth(self) -> None:
        """Test device with API key in query parameter."""
        dev = sy.http.Device(
            name="Test Device",
            rack=1,
            host="localhost:8080",
            auth={
                "type": "api_key",
                "send_as": "query_param",
                "parameter": "api_key",
                "key": "abc123",
            },
        )
        auth = obj(dev.properties, "auth")
        assert auth["type"] == "api_key"
        assert auth["send_as"] == "query_param"
        assert auth["parameter"] == "api_key"

    def test_device_auto_key_generation(self) -> None:
        """Test that Device auto-generates a key if not provided."""
        dev1 = sy.http.Device(name="Test Device", rack=1, host="localhost:8080")
        dev2 = sy.http.Device(name="Test Device", rack=1, host="localhost:8080")
        assert dev1.key != ""
        assert dev2.key != ""
        assert dev1.key != dev2.key


@pytest.mark.http
class TestHTTPHealthCheck:
    """Tests for HTTP HealthCheck configuration."""

    def test_health_check_defaults(self) -> None:
        """Test that HealthCheck has correct defaults."""
        hc = sy.http.HealthCheck()
        assert hc.method == "GET"
        assert hc.path == "/health"
        assert hc.response is None
        assert hc.headers is None
        assert hc.query_params is None
        assert hc.body is None

    def test_health_check_custom_path(self) -> None:
        """Test health check with custom path."""
        hc = sy.http.HealthCheck(path="/api/v1/status")
        assert hc.path == "/api/v1/status"

    def test_health_check_post_with_body(self) -> None:
        """Test health check with POST method and body."""
        hc = sy.http.HealthCheck(
            method="POST",
            path="/api/v1/ping",
            body='{"check": true}',
        )
        assert hc.method == "POST"
        assert hc.body == '{"check": true}'

    def test_health_check_with_response_validation(self) -> None:
        """Test health check with response validation."""
        hc = sy.http.HealthCheck(
            path="/health",
            response=sy.http.ExpectedResponse(
                pointer="/status",
                expected_value_type="string",
                expected_value="ok",
            ),
        )
        assert hc.response is not None
        assert hc.response.pointer == "/status"
        assert hc.response.expected_value == "ok"

    def test_health_check_none_excluded_from_device_properties(self) -> None:
        """Test that None values are excluded from health check in device properties."""
        dev = sy.http.Device(name="Test Device", rack=1, host="localhost:8080")
        hc = obj(dev.properties, "health_check")
        assert "headers" not in hc
        assert "query_params" not in hc
        assert "body" not in hc
        assert "response" not in hc

    def test_health_check_in_device(self) -> None:
        """Test that health check is properly stored in device properties."""
        dev = sy.http.Device(
            name="Test Device",
            rack=1,
            host="localhost:8080",
            health_check=sy.http.HealthCheck(
                path="/api/status",
                headers=[http.Header(name="Accept", value="application/json")],
            ),
        )
        hc = obj(dev.properties, "health_check")
        assert hc["path"] == "/api/status"
        assert hc["method"] == "GET"
        assert hc["headers"] == [{"name": "Accept", "value": "application/json"}]

    def test_health_check_validate_response_flag(self) -> None:
        """Test that validate_response mirrors whether a response is configured."""
        dev = sy.http.Device(name="Test Device", rack=1, host="localhost:8080")
        assert obj(dev.properties, "health_check")["validate_response"] is False
        dev = sy.http.Device(
            name="Test Device",
            rack=1,
            host="localhost:8080",
            health_check=sy.http.HealthCheck(
                response=sy.http.ExpectedResponse(
                    pointer="/status",
                    expected_value_type="string",
                    expected_value="ok",
                ),
            ),
        )
        assert obj(dev.properties, "health_check")["validate_response"] is True


@pytest.mark.http
class TestHTTPDevicePropertyUpdates:
    """Tests that device properties are correctly updated with channel mappings."""

    def test_max_concurrent_requests_round_trip(self, client: sy.Synnax) -> None:
        """Test that max_concurrent_requests survives create and retrieve."""
        rack = client.racks.retrieve_embedded_rack()
        device = sy.http.Device(
            host="127.0.0.1:8080",
            secure=False,
            max_concurrent_requests=3,
            name="Test HTTP Cap Device",
            rack=rack.key,
        )
        client.devices.create(device)
        retrieved = client.devices.retrieve(key=device.key)
        assert retrieved.properties["max_concurrent_requests"] == 3

    def test_write_task_updates_device_properties(self, client: sy.Synnax) -> None:
        """Test that configuring a WriteTask records the command channel of each field
        of each enabled endpoint in device properties."""
        rack = client.racks.retrieve_embedded_rack()
        device = sy.http.Device(
            host="127.0.0.1:8080",
            secure=False,
            name="Test HTTP Write Device",
            rack=rack.key,
        )
        client.devices.create(device)

        suffix = random_name()
        cmd_time = client.channels.create(
            name=f"http_cmd_time_{suffix}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        cmd_ch = client.channels.create(
            name=f"http_cmd_{suffix}",
            data_type=sy.DataType.FLOAT64,
            index=cmd_time.key,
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
                        sy.icd.ChannelWriteBinding(field=value.key, channel=cmd_ch.key),
                        sy.icd.ValueWriteBinding(
                            field=mode.key, value=sy.icd.StringWriteValue(value="AUTO")
                        ),
                    ],
                ),
            )

        task = sy.http.WriteTask(
            name="Test HTTP Write",
            device=device.key,
            endpoints=[
                endpoint("/api/v1/setpoint"),
                endpoint("/api/v1/off", disabled=True),
            ],
        )
        task.update_device_properties(client.devices)

        props = client.devices.retrieve(key=device.key).properties
        assert obj(props, "write") == {f"PUT /api/v1/setpoint#{value.key}": cmd_ch.key}

    def test_write_task_keeps_stored_channel_of_unset_binding(
        self, client: sy.Synnax
    ) -> None:
        """Should keep the stored command channel of a field whose binding has no
        channel yet."""
        value = sy.icd.FloatJSONField(name="value", pointer="/value")
        message = sy.icd.Message(
            name="PUT /api/v1/setpoint", payload=sy.icd.JSONPayload(fields=[value])
        )
        ic = client.icds.create(name=random_name(), messages=[message])
        stored = client.channels.create(
            name=f"http_cmd_{random_name()}",
            virtual=True,
            data_type=sy.DataType.FLOAT64,
        )
        key = f"PUT /api/v1/setpoint#{value.key}"
        device = sy.http.Device(
            host="127.0.0.1:8080",
            secure=False,
            name="Test HTTP Stored Server",
            rack=client.racks.retrieve_embedded_rack().key,
        )
        device.properties["write"] = {key: stored.key}
        client.devices.create(device)
        task = sy.http.WriteTask(
            name="Test HTTP Unset Binding",
            device=device.key,
            endpoints=[
                sy.http.WriteEndpoint(
                    method="PUT",
                    path="/api/v1/setpoint",
                    icd=ic.key,
                    message=sy.icd.WriteMessage(
                        message=message.key,
                        bindings=[sy.icd.ChannelWriteBinding(field=value.key)],
                    ),
                )
            ],
        )
        task.update_device_properties(client.devices)

        props = client.devices.retrieve(key=device.key).properties
        assert obj(props, "write") == {key: stored.key}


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

    def test_keeps_absent_health_check_rows(self) -> None:
        """Should keep health check rows that a stored device omits."""
        check = sy.http.HealthCheck.model_validate(
            {"headers": None, "query_params": None}
        )
        assert check.headers is None
        assert check.query_params is None

    def test_drops_stored_health_check_rows_with_no_name(self) -> None:
        """Should drop the stored health check rows that have no name."""
        check = sy.http.HealthCheck.model_validate(
            {
                "headers": [
                    {"name": "", "value": "x"},
                    {"name": "Accept", "value": "json"},
                ],
                "query_params": [{"parameter": "", "value": "1"}],
            }
        )
        assert check.headers is not None
        assert [h.name for h in check.headers] == ["Accept"]
        assert check.query_params == []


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
