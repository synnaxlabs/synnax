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
from synnax.exceptions import PathError
from tests.task_targets import TaskTargets
from x.strings import random_name


@pytest.fixture
def opc_server(client: sy.Synnax, task_targets: TaskTargets) -> sy.opcua.server.Key:
    """Creates an OPC UA server on the rack of task_targets."""
    return client.opcua.servers.create(
        sy.opcua.server.Server(
            rack=task_targets.rack,
            name=random_name(),
            connection=sy.opcua.server.Connection(endpoint="opc.tcp://localhost:4840"),
        )
    ).key


@pytest.mark.opcua
class TestOPCReadTask:
    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "basic_config",
                "data": {
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "sample_rate": 10,
                    "stream_rate": 5,
                    "sampling": {"type": "unary"},
                    "data_saving_disabled": True,
                    "auto_start": True,
                    "channels": [
                        {
                            "node_name": "",
                            "key": "k09AWoiyLxN",
                            "node_id": "NS=2;I=8",
                            "channel": 1234,
                            "disabled": False,
                        },
                    ],
                },
            },
            {
                "name": "non_array_sampling",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "sample_rate": 10,
                    "stream_rate": 5,
                    "sampling": {"type": "unary"},
                    "data_saving_disabled": True,
                    "auto_start": False,
                    "channels": [
                        {
                            "key": "k09AWoiyLxN",
                            "node_id": "NS=2;I=8",
                            "channel": 1234,
                            "disabled": False,
                        },
                    ],
                },
            },
            {
                "name": "namespace_uri_node_id",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "sample_rate": 10,
                    "stream_rate": 5,
                    "channels": [
                        {
                            "key": "k09AWoiyLxN",
                            "node_id": "nsu=urn:synnax:test;s=Pressure",
                            "channel": 1234,
                        },
                    ],
                },
            },
            {
                "name": "array_sampling",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "sample_rate": 10,
                    "data_saving_disabled": True,
                    "auto_start": True,
                    "sampling": {"type": "array", "size": 1},
                    "channels": [
                        {
                            "key": "k09AWoiyLxN",
                            "node_id": "NS=2;I=8",
                            "node_name": "some-node-name",
                            "channel": 1234,
                            "disabled": False,
                        },
                    ],
                },
            },
        ],
    )
    def test_parse_opc_read_task(self, test_data: dict[str, object]) -> None:
        """Test that ReadConfig can parse various configurations correctly."""
        input_data = test_data["data"]
        sy.opcua.ReadConfig.model_validate(input_data)

    def test_rejects_a_legacy_device_key(self) -> None:
        """Should reject a device key that is not an OPC UA server key."""
        with pytest.raises(ValidationError):
            sy.opcua.ReadConfig.model_validate({"device": "some-device-key"})

    def test_no_server_by_default(self) -> None:
        """Should leave the server absent when none is given."""
        assert sy.opcua.ReadTask().config.device is None

    def test_unary_sampling_by_default(self) -> None:
        """Should sample one value per node when no sampling is given."""
        task = sy.opcua.ReadTask(device=uuid4())
        assert task.config.model_dump()["sampling"] == {"type": "unary"}

    def test_schema_rates_by_default(self) -> None:
        """Should sample at 50 Hz and stream at 25 Hz when no rates are given."""
        task = sy.opcua.ReadTask(device=uuid4())
        assert task.config.sample_rate == sy.Rate(50)
        assert task.config.stream_rate == sy.Rate(25)

    def test_stream_rate_at_most_a_low_sample_rate(self) -> None:
        """Should stream at the sample rate when only a rate below 25 Hz is given."""
        task = sy.opcua.ReadTask(device=uuid4(), sample_rate=10)
        assert task.config.stream_rate == sy.Rate(10)

    def test_given_stream_rate(self) -> None:
        """Should keep a stream rate that the caller gives."""
        task = sy.opcua.ReadTask(device=uuid4(), sample_rate=10, stream_rate=2)
        assert task.config.stream_rate == sy.Rate(2)

    def test_array_sampling(self) -> None:
        """Should write the array sampling and its size."""
        task = sy.opcua.ReadTask(
            device=uuid4(),
            sampling=sy.opcua.ArraySampling(size=5),
        )
        assert task.config.model_dump()["sampling"] == {"type": "array", "size": 5}

    def test_read_config_rejects_zero_sample_rate(self) -> None:
        """Should reject a sample rate of 0, which the task read config forbids."""
        with pytest.raises(ValidationError, match="sample_rate"):
            sy.opcua.ReadConfig(device=uuid4(), sample_rate=sy.Rate(0))

    def test_read_config_bounds_samples_per_read(self) -> None:
        """Should refuse a read that holds more than 100,000,000 samples, except
        while the stream rate is 0."""

        def config(stream_rate: float) -> sy.opcua.ReadConfig:
            return sy.opcua.ReadConfig.model_validate(
                {
                    "sample_rate": 1e9,
                    "stream_rate": stream_rate,
                    "channels": [
                        {"key": "a", "node_id": "ns=2;i=1"},
                        {"key": "b", "node_id": "ns=2;i=2", "disabled": True},
                    ],
                }
            )

        with pytest.raises(ValidationError, match="sample_rate: must be at most"):
            config(9.9)
        assert config(10).stream_rate == sy.Rate(10)
        assert config(0).stream_rate == sy.Rate(0)

    def test_array_sampling_rejects_zero_size(self) -> None:
        """Should reject an array size of 0."""
        with pytest.raises(ValidationError):
            sy.opcua.ArraySampling(size=0)

    def test_configure_a_disabled_channel_with_no_name(
        self, client: sy.Synnax, opc_server: sy.opcua.server.Key
    ) -> None:
        """Should ask for no name and create no channel for a disabled entry."""
        task = sy.opcua.ReadTask(
            name=random_name(),
            device=opc_server,
            channels=[
                sy.opcua.ReadChannel(
                    node_id="NS=2;I=8",
                    name=random_name(),
                    data_type=sy.DataType.FLOAT32,
                ),
                sy.opcua.ReadChannel(
                    node_id="NS=2;I=9", data_type=sy.DataType.FLOAT32, disabled=True
                ),
            ],
        )
        client.tasks.configure(task)
        got = sy.opcua.ReadTask(client.tasks.retrieve(name=task.name))
        assert got.config.channels[0].channel != 0
        assert got.config.channels[1].channel == 0

    def test_configure_an_entry_with_no_name(
        self, client: sy.Synnax, opc_server: sy.opcua.server.Key
    ) -> None:
        """Should ask for the name of the entry, and deploy once it has one."""
        entry = sy.opcua.ReadChannel(node_id="NS=2;I=8")
        task = sy.opcua.ReadTask(
            name=random_name(), device=opc_server, channels=[entry]
        )
        with pytest.raises(
            PathError, match="enter a name for the channel of node"
        ) as refused:
            client.tasks.configure(task)
        assert refused.value.path == ["config", "channels", "0", "name"]
        task.config.channels[0].name = random_name()
        client.tasks.configure(task)
        key = task.config.channels[0].channel
        assert client.channels.retrieve(key).handle == task.config.channels[0].name

    @pytest.mark.parametrize(
        "data_type", ["boolean", "uint8", "int16", "string", "timestamp"]
    )
    def test_configure_a_channel_of_an_entry_with_no_data_type(
        self,
        client: sy.Synnax,
        opc_server: sy.opcua.server.Key,
        data_type: str,
    ) -> None:
        """Should keep the channel and its data type for a read and a write."""
        read, command = client.channels.create(
            [
                sy.Channel(name=random_name(), data_type=data_type, virtual=True)
                for _ in range(2)
            ]
        )
        client.tasks.configure(
            sy.opcua.ReadTask(
                name=random_name(),
                device=opc_server,
                channels=[sy.opcua.ReadChannel(node_id="NS=2;I=8", channel=read.key)],
            )
        )
        client.tasks.configure(
            sy.opcua.WriteTask(
                name=random_name(),
                device=opc_server,
                channels=[
                    sy.opcua.WriteChannel(node_id="NS=2;I=9", cmd_channel=command.key)
                ],
            )
        )
        for key in (read.key, command.key):
            assert client.channels.retrieve(key).data_type == data_type

    @pytest.mark.parametrize(
        ("node_type", "command_type"),
        [
            (sy.DataType.BOOLEAN, sy.DataType.FLOAT32),
            (sy.DataType.FLOAT32, sy.DataType.BOOLEAN),
            (sy.DataType.FLOAT32, sy.DataType.STRING),
        ],
    )
    def test_configure_an_output_with_a_command_of_another_kind(
        self,
        client: sy.Synnax,
        opc_server: sy.opcua.server.Key,
        node_type: sy.DataType,
        command_type: sy.DataType,
    ) -> None:
        """Should keep the command channel and its data type."""
        command = client.channels.create(
            name=random_name(), data_type=command_type, virtual=True
        )
        client.tasks.configure(
            sy.opcua.WriteTask(
                name=random_name(),
                device=opc_server,
                channels=[
                    sy.opcua.WriteChannel(
                        node_id="NS=2;I=9", data_type=node_type, cmd_channel=command.key
                    )
                ],
            )
        )
        assert client.channels.retrieve(command.key).data_type == command_type

    def test_configure_a_float_entry_on_an_integer_channel(
        self, client: sy.Synnax, opc_server: sy.opcua.server.Key
    ) -> None:
        """Should make the channel a float, so the values keep their decimals."""
        ch = client.channels.create(
            name=random_name(), data_type=sy.DataType.INT16, virtual=True
        )
        client.tasks.configure(
            sy.opcua.ReadTask(
                name=random_name(),
                device=opc_server,
                channels=[
                    sy.opcua.ReadChannel(
                        node_id="NS=2;I=8",
                        channel=ch.key,
                        data_type=sy.DataType.FLOAT32,
                    )
                ],
            )
        )
        got = client.channels.retrieve(ch.key)
        assert got.data_type == sy.DataType.FLOAT32

    def test_configure_a_scale_on_an_integer_channel(
        self, client: sy.Synnax, opc_server: sy.opcua.server.Key
    ) -> None:
        """Should make the channel a float when its entry gets a scale."""
        task = sy.opcua.ReadTask(
            name=random_name(),
            device=opc_server,
            channels=[
                sy.opcua.ReadChannel(
                    node_id="NS=2;I=8", name=random_name(), data_type=sy.DataType.INT16
                )
            ],
        )
        client.tasks.configure(task)
        key = task.config.channels[0].channel
        assert client.channels.retrieve(key).data_type == sy.DataType.INT16
        task.config.channels[0].scale = client.scales.create(
            name=random_name(), curve=sy.curve.linear()
        ).key
        client.tasks.configure(task)
        assert task.config.channels[0].channel == key
        assert client.channels.retrieve(key).data_type == sy.DataType.FLOAT64

    def test_create_and_retrieve_task(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        opc_server: sy.opcua.server.Key,
    ) -> None:
        """Test that ReadTask can be created and retrieved from the database."""
        task = sy.opcua.ReadTask(
            name="test-task",
            device=opc_server,
            sample_rate=10,
            stream_rate=5,
            sampling=sy.opcua.UnarySampling(),
            channels=[
                sy.opcua.ReadChannel(
                    key="k09AWoiyLxN",
                    node_id="NS=2;I=8",
                    channel=1234,
                )
            ],
        )
        createdTask = task_targets.create(task, "test-task")
        retrieved = sy.opcua.ReadTask(client.tasks.retrieve(createdTask.key))
        assert retrieved.config.model_dump(exclude={"key"}) == task.config.model_dump(
            exclude={"key"}
        )

    def test_nan_fill_enabled_round_trip(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        opc_server: sy.opcua.server.Key,
    ) -> None:
        """Should keep nan_fill_enabled through a create and retrieve."""
        task = sy.opcua.ReadTask(
            name="test-task", device=opc_server, nan_fill_enabled=True
        )
        created = task_targets.create(task, "test-task")
        retrieved = client.tasks.retrieve(key=created.key)
        assert sy.opcua.ReadTask(retrieved).config.nan_fill_enabled is True

    def test_time_round_trip(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        opc_server: sy.opcua.server.Key,
    ) -> None:
        """Should keep the time node through a create and retrieve."""
        time = sy.opcua.TimeNode(node_id="NS=2;I=7", node_name="Clock")
        task = sy.opcua.ReadTask(name="test-task", device=opc_server, time=time)
        created = task_targets.create(task, "test-task")
        retrieved = client.tasks.retrieve(key=created.key)
        assert sy.opcua.ReadTask(retrieved).config.time == time

    def test_no_time_by_default(self) -> None:
        """Should time the reads by the Driver clock when no time node is given."""
        assert sy.opcua.ReadTask(name="test-task").config.time is None


@pytest.mark.opcua
class TestOPCWriteTask:
    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "basic_write_config",
                "data": {
                    "device": "474503CF-49FD-11EF-80E5-91C59E7C9645",
                    "auto_start": True,
                    "channels": [
                        {
                            "key": "k09AWoiyLxN",
                            "node_id": "ns=2;i=8",
                            "cmd_channel": 1234,
                            "disabled": False,
                        },
                    ],
                },
            },
            {
                "name": "multiple_channels_config",
                "data": {
                    "device": "6f1c2a8e-3b4d-4e5f-8a9b-0c1d2e3f4a5b",
                    "auto_start": False,
                    "channels": [
                        {
                            "key": "k09AWoiyLxN",
                            "node_id": "ns=2;i=8",
                            "cmd_channel": 1234,
                            "disabled": False,
                        },
                        {
                            "key": "k10BWoiyLxN",
                            "node_id": "ns=2;i=10",
                            "cmd_channel": 5678,
                            "disabled": False,
                        },
                    ],
                },
            },
        ],
    )
    def test_parse_opc_write_task(self, test_data: dict[str, object]) -> None:
        """Test that WriteConfig can parse various configurations correctly."""
        input_data = test_data["data"]
        sy.opcua.WriteConfig.model_validate(input_data)

    def test_create_and_retrieve_write_task(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        opc_server: sy.opcua.server.Key,
    ) -> None:
        """Test that WriteTask can be created and retrieved from the database."""
        task = sy.opcua.WriteTask(
            name="test-write-task",
            device=opc_server,
            auto_start=True,
            channels=[
                sy.opcua.WriteChannel(
                    key="k09AWoiyLxN",
                    node_id="ns=2;i=8",
                    cmd_channel=1234,
                )
            ],
        )
        createdTask = task_targets.create(task, "test-write-task")
        retrieved = sy.opcua.WriteTask(client.tasks.retrieve(createdTask.key))
        assert retrieved.config.model_dump(exclude={"key"}) == task.config.model_dump(
            exclude={"key"}
        )

    def test_write_task_disabled_channels(self, client: sy.Synnax) -> None:
        """Test that disabled channels are handled correctly."""
        task = sy.opcua.WriteTask(
            name=f"test-disabled-channels {uuid4()}",
            device=uuid4(),
            auto_start=False,
            channels=[
                sy.opcua.WriteChannel(
                    key="k09AWoiyLxN",
                    node_id="ns=2;i=8",
                    cmd_channel=1234,
                    disabled=False,
                ),
                sy.opcua.WriteChannel(
                    key="k10BWoiyLxN",
                    node_id="ns=2;i=9",
                    cmd_channel=5678,
                    disabled=True,
                ),
            ],
        )
        assert len(task.config.channels) == 2
        assert task.config.channels[0].disabled is False
        assert task.config.channels[1].disabled is True

    def test_rejects_a_legacy_device_key(self) -> None:
        """Should reject a device key that is not an OPC UA server key."""
        with pytest.raises(ValidationError):
            sy.opcua.WriteConfig.model_validate({"device": "some-device-key"})

    def test_write_channel_auto_key_generation(self) -> None:
        """Test that the WriteTask assigns keys to channels missing one."""
        task = sy.opcua.WriteTask(
            name="test",
            device=uuid4(),
            channels=[
                sy.opcua.WriteChannel(
                    node_id="ns=2;i=8",
                    cmd_channel=1234,
                )
            ],
        )
        channel = task.config.channels[0]
        assert channel.key != ""
        assert len(channel.key) > 0

    def test_write_task_serialization_round_trip(
        self,
        task_targets: TaskTargets,
        opc_server: sy.opcua.server.Key,
    ) -> None:
        """Test that task can be serialized and deserialized correctly."""
        original_task = sy.opcua.WriteTask(
            name="test-round-trip",
            device=opc_server,
            auto_start=False,
            channels=[
                sy.opcua.WriteChannel(
                    key="k09AWoiyLxN",
                    node_id="ns=2;i=8",
                    cmd_channel=1234,
                    disabled=False,
                ),
                sy.opcua.WriteChannel(
                    key="k10BWoiyLxN",
                    node_id="ns=2;i=10",
                    cmd_channel=5678,
                    disabled=True,
                ),
            ],
        )

        created_task = task_targets.create(original_task, "test-round-trip")

        retrieved_task = sy.opcua.WriteTask(created_task)

        assert retrieved_task.config.device == original_task.config.device
        assert retrieved_task.config.auto_start == original_task.config.auto_start
        assert len(retrieved_task.config.channels) == len(original_task.config.channels)

        for orig_ch, retr_ch in zip(
            original_task.config.channels, retrieved_task.config.channels, strict=True
        ):
            assert retr_ch.key == orig_ch.key
            assert retr_ch.node_id == orig_ch.node_id
            assert retr_ch.cmd_channel == orig_ch.cmd_channel
            assert retr_ch.disabled == orig_ch.disabled


@pytest.mark.opcua
class TestOPCServerResource:
    """Tests for the typed OPC UA server resource."""

    KEY = UUID("11111111-1111-4111-8111-111111111111")
    SERVER: ClassVar[dict[str, Any]] = {
        "rack": 1,
        "name": "PLC",
        "connection": {"endpoint": "opc.tcp://plc:4840"},
    }
    SIGNED: ClassVar[dict[str, Any]] = {"mode": "sign", "policy": "Basic256Sha256"}

    def test_applies_the_defaults(self) -> None:
        """Should parse a server and fill in its connection defaults."""
        server = sy.opcua.server.Server.model_validate(self.SERVER)
        assert isinstance(server.connection.auth, sy.opcua.server.AnonymousAuth)
        assert isinstance(server.connection.security, sy.opcua.server.NoneSecurity)
        assert server.connection.client_timeout == 5 * sy.TimeSpan.SECOND

    def test_defaults_a_secured_connection_to_first_use(self) -> None:
        """Should trust the first server certificate by default."""
        server = sy.opcua.server.Server.model_validate(
            {
                **self.SERVER,
                "connection": {**self.SERVER["connection"], "security": self.SIGNED},
            }
        )
        security = server.connection.security
        assert isinstance(security, sy.opcua.server.SignSecurity)
        assert isinstance(security.server_trust, sy.opcua.server.FirstUseTrust)

    @pytest.mark.parametrize(
        "change",
        [
            {"security": {"mode": "sign", "policy": "None"}},
            {"auth": {"type": "username", "username": ""}},
            {"client_timeout": 99 * sy.TimeSpan.MILLISECOND},
            {"session_timeout": 999 * sy.TimeSpan.MILLISECOND},
            {"read_node_timeout": 0},
            {"read_node_timeout": -1},
        ],
    )
    def test_rejects_an_invalid_connection(self, change: dict[str, Any]) -> None:
        """Should reject a bad policy, an empty user name, and bad timeouts."""
        with pytest.raises(ValidationError):
            sy.opcua.server.Server.model_validate(
                {**self.SERVER, "connection": {**self.SERVER["connection"], **change}}
            )

    def test_accepts_a_channel_lifetime_in_milliseconds(self) -> None:
        """Should accept a secure channel lifetime that is a whole number of ms."""
        lifetime = 90 * sy.TimeSpan.SECOND
        server = sy.opcua.server.Server.model_validate(
            {
                **self.SERVER,
                "connection": {
                    **self.SERVER["connection"],
                    "secure_channel_lifetime": lifetime,
                },
            }
        )
        assert server.connection.secure_channel_lifetime == lifetime

    def test_rejects_a_channel_lifetime_below_a_millisecond(self) -> None:
        """Should refuse a secure channel lifetime that is not a whole number of ms."""
        with pytest.raises(ValidationError, match="must be a multiple of 1000000"):
            sy.opcua.server.Server.model_validate(
                {
                    **self.SERVER,
                    "connection": {
                        **self.SERVER["connection"],
                        "secure_channel_lifetime": sy.TimeSpan.SECOND
                        + sy.TimeSpan.MICROSECOND,
                    },
                }
            )

    def test_rejects_a_server_without_a_rack(self) -> None:
        """Should require the rack of a server."""
        with pytest.raises(ValidationError):
            sy.opcua.server.Server.model_validate({**self.SERVER, "rack": 0})

    def test_rejects_a_certificate_login_with_a_nil_certificate(self) -> None:
        """Should require the certificate of a certificate login."""
        with pytest.raises(ValidationError):
            sy.opcua.server.Server.model_validate(
                {
                    **self.SERVER,
                    "connection": {
                        **self.SERVER["connection"],
                        "auth": {
                            "type": "certificate",
                            "certificate": "00000000-0000-0000-0000-000000000000",
                        },
                    },
                }
            )

    def test_resource_id(self) -> None:
        """Should name the server by its key under the opcua_server type."""
        assert sy.opcua.server.resource_id(self.KEY).type == "opcua_server"
        assert sy.opcua.server.resource_id(self.KEY).key == str(self.KEY)
