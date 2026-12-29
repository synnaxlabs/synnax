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
from tests.channel import create_stored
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

    def test_configure_binds_no_time_node(
        self,
        client: sy.Synnax,
        opc_server: sy.opcua.server.Key,
    ) -> None:
        """Should bind only the read channels, not the time node."""
        ch = create_stored(client, sy.DataType.FLOAT32)
        task = sy.opcua.ReadTask(
            name=f"test-task {uuid4()}",
            device=opc_server,
            time=sy.opcua.TimeNode(node_id="i=2258", node_name="CurrentTime"),
            channels=[sy.opcua.ReadChannel(node_id="i=2256", channel=ch.key)],
        )
        client.tasks.configure(task)
        server = client.opcua.servers.retrieve(key=opc_server)
        assert [(r.node, r.channel) for r in server.reads] == [("i=2256", ch.key)]

    def test_configure_binds_the_nodes_on_the_server(
        self,
        client: sy.Synnax,
        opc_server: sy.opcua.server.Key,
    ) -> None:
        """Should bind each read channel to its node on the server, and rebind a node
        to the channel of a later configure."""
        speed, double, replaced = client.channels.create(
            [
                sy.Channel(name=random_name(), data_type=sy.DataType.FLOAT32)
                for _ in range(3)
            ]
        )
        task = sy.opcua.ReadTask(
            name=f"test-task {uuid4()}",
            device=opc_server,
            channels=[
                sy.opcua.ReadChannel(
                    node_id="nsu=urn:test;s=Motor", field="Speed", channel=speed.key
                ),
                sy.opcua.ReadChannel(node_id="NS=2;I=8", channel=double.key),
            ],
        )
        client.tasks.configure(task)
        server = client.opcua.servers.retrieve(key=opc_server)
        assert server.reads == [
            sy.opcua.server.Read(
                key=str(speed.key),
                node="nsu=urn:test;s=Motor",
                field="Speed",
                channel=speed.key,
            )
        ]
        assert server.unresolved == [
            sy.opcua.server.ReadUnresolved(
                key=str(double.key),
                node="NS=2;I=8",
                channel=double.key,
            )
        ]
        task.config.channels[0].channel = replaced.key
        client.tasks.configure(task)
        server = client.opcua.servers.retrieve(key=opc_server)
        assert [r.channel for r in server.reads] == [replaced.key]
        assert [u.channel for u in server.unresolved] == [double.key]

    def test_configure_rebinds_a_channel_from_a_stale_server(
        self,
        client: sy.Synnax,
        opc_server: sy.opcua.server.Key,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should move the binding of a channel to the node of a configure that read
        the server before another configure bound the channel."""
        ch = create_stored(client, sy.DataType.FLOAT32)
        stale = client.opcua.servers.retrieve(key=opc_server)

        def read_task(node: str) -> sy.opcua.ReadTask:
            return sy.opcua.ReadTask(
                name=f"test-task {uuid4()}",
                device=opc_server,
                channels=[sy.opcua.ReadChannel(node_id=node, channel=ch.key)],
            )

        client.tasks.configure(read_task("ns=2;s=A"))
        monkeypatch.setattr(sy.opcua.server.Client, "retrieve", lambda *_, **__: stale)
        client.tasks.configure(read_task("nsu=urn:test;s=B"))
        monkeypatch.undo()
        server = client.opcua.servers.retrieve(key=opc_server)
        assert [(r.channel, r.node) for r in server.reads] == [
            (ch.key, "nsu=urn:test;s=B")
        ]
        assert server.unresolved == []

    def test_configure_rebinds_a_changed_field(
        self,
        client: sy.Synnax,
        opc_server: sy.opcua.server.Key,
    ) -> None:
        """Should rebind a channel whose field changes on the same node."""
        ch = create_stored(client, sy.DataType.FLOAT32)
        task = sy.opcua.ReadTask(
            name=f"test-task {uuid4()}",
            device=opc_server,
            channels=[
                sy.opcua.ReadChannel(
                    node_id="nsu=urn:test;s=Motor", field="Speed", channel=ch.key
                )
            ],
        )
        client.tasks.configure(task)
        task.config.channels[0].field = "Torque"
        client.tasks.configure(task)
        server = client.opcua.servers.retrieve(key=opc_server)
        assert [(r.channel, r.field) for r in server.reads] == [(ch.key, "Torque")]

    def test_configure_swaps_the_nodes_of_two_channels(
        self,
        client: sy.Synnax,
        opc_server: sy.opcua.server.Key,
    ) -> None:
        """Should bind each channel to the node of the other after a swap."""
        first, second = client.channels.create(
            [
                sy.Channel(name=random_name(), data_type=sy.DataType.FLOAT32)
                for _ in range(2)
            ]
        )
        task = sy.opcua.ReadTask(
            name=f"test-task {uuid4()}",
            device=opc_server,
            channels=[
                sy.opcua.ReadChannel(node_id="nsu=urn:test;s=A", channel=first.key),
                sy.opcua.ReadChannel(node_id="nsu=urn:test;s=B", channel=second.key),
            ],
        )
        client.tasks.configure(task)
        task.config.channels[0].node_id = "nsu=urn:test;s=B"
        task.config.channels[1].node_id = "nsu=urn:test;s=A"
        client.tasks.configure(task)
        server = client.opcua.servers.retrieve(key=opc_server)
        assert {r.channel: r.node for r in server.reads} == {
            first.key: "nsu=urn:test;s=B",
            second.key: "nsu=urn:test;s=A",
        }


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

    def test_configure_binds_the_nodes_on_the_server(
        self,
        client: sy.Synnax,
        opc_server: sy.opcua.server.Key,
    ) -> None:
        """Should bind each command channel to its node on the server."""
        cmd = client.channels.create(
            name=random_name(), data_type=sy.DataType.FLOAT32, virtual=True
        )
        task = sy.opcua.WriteTask(
            name=f"test-task {uuid4()}",
            device=opc_server,
            channels=[sy.opcua.WriteChannel(node_id="i=2258", cmd_channel=cmd.key)],
        )
        client.tasks.configure(task)
        server = client.opcua.servers.retrieve(key=opc_server)
        assert server.writes == [
            sy.opcua.server.Write(key=str(cmd.key), node="i=2258", channel=cmd.key)
        ]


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
        assert server.reads == []
        assert server.writes == []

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

    def test_parses_a_read_without_an_index(self) -> None:
        """Should parse a read that names only its node and channel."""
        srv = sy.opcua.server.Server.model_validate(
            {**self.SERVER, "reads": [{"key": "2", "node": "i=85", "channel": 2}]}
        )
        assert srv.reads == [sy.opcua.server.Read(key="2", node="i=85", channel=2)]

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
