#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable
from typing import Any, ClassVar, override
from uuid import UUID

import pytest
from pydantic import JsonValue, ValidationError

import synnax as sy
from freighter import Middleware, UnaryClient
from freighter.transport import RQ, RS
from tests.json_value import arr, obj
from tests.task_targets import TaskTargets
from tests.user import create_user_client
from x import net
from x.strings import random_name
from x.testutil import untyped


@pytest.fixture
def modbus_server(client: sy.Synnax, task_targets: TaskTargets) -> sy.modbus.server.Key:
    """Creates a typed Modbus server on the rack of task_targets."""
    return client.modbus.servers.create(
        sy.modbus.server.Server(
            rack=task_targets.rack,
            name=random_name(),
            connection=sy.modbus.server.TCPConnection(
                address=net.Address(host="localhost", port=502)
            ),
        )
    ).key


class InterleavedClient(UnaryClient):
    """Runs a callback once, between the read and the dispatch of a deploy, so the
    deploy edits a stale copy of the server."""

    def __init__(
        self, wrapped: UnaryClient, before_dispatch: Callable[[], None]
    ) -> None:
        self._wrapped = wrapped
        self._before_dispatch: Callable[[], None] | None = before_dispatch

    @override
    def use(self, *args: Middleware) -> None:
        self._wrapped.use(*args)

    @override
    def send(
        self,
        target: str,
        req: RQ,
        res_t: type[RS],
        *,
        params: dict[str, str] | None = None,
    ) -> RS:
        if target == "/modbus/server/dispatch" and self._before_dispatch is not None:
            before, self._before_dispatch = self._before_dispatch, None
            before()
        return self._wrapped.send(target, req, res_t, params=params)


@pytest.mark.modbus
class TestModbusReadTask:
    """Tests for Modbus TCP Read Task configuration and validation."""

    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "basic_holding_register",
                "data": {
                    "device": "4f1c2a9e-8d3b-4c6a-9e2f-1b7d5a3c8e04",
                    "sample_rate": 10,
                    "stream_rate": 5,
                    "data_saving_disabled": True,
                    "auto_start": True,
                    "channels": [
                        {
                            "type": "holding_register",
                            "key": "holding-reg-1",
                            "disabled": False,
                            "address": 0,
                            "channel": 1234,
                            "data_type": "float32",
                            "bytes_swapped": False,
                            "words_swapped": False,
                        },
                    ],
                },
            },
            {
                "name": "input_register",
                "data": {
                    "device": "4f1c2a9e-8d3b-4c6a-9e2f-1b7d5a3c8e04",
                    "sample_rate": 100,
                    "stream_rate": 50,
                    "data_saving_disabled": False,
                    "auto_start": False,
                    "channels": [
                        {
                            "type": "input_register",
                            "key": "input-reg-1",
                            "disabled": False,
                            "address": 100,
                            "channel": 5678,
                            "data_type": "uint32",
                            "bytes_swapped": True,
                            "words_swapped": False,
                        },
                    ],
                },
            },
            {
                "name": "coil_input",
                "data": {
                    "device": "4f1c2a9e-8d3b-4c6a-9e2f-1b7d5a3c8e04",
                    "sample_rate": 20,
                    "stream_rate": 10,
                    "data_saving_disabled": False,
                    "auto_start": True,
                    "channels": [
                        {
                            "type": "coil",
                            "key": "coil-1",
                            "disabled": False,
                            "address": 0,
                            "channel": 9012,
                        },
                    ],
                },
            },
            {
                "name": "discrete_input",
                "data": {
                    "device": "4f1c2a9e-8d3b-4c6a-9e2f-1b7d5a3c8e04",
                    "sample_rate": 50,
                    "stream_rate": 25,
                    "data_saving_disabled": True,
                    "auto_start": False,
                    "channels": [
                        {
                            "type": "discrete_input",
                            "key": "discrete-1",
                            "disabled": False,
                            "address": 10,
                            "channel": 3456,
                        },
                    ],
                },
            },
            {
                "name": "mixed_channels",
                "data": {
                    "device": "4f1c2a9e-8d3b-4c6a-9e2f-1b7d5a3c8e04",
                    "sample_rate": 100,
                    "stream_rate": 50,
                    "data_saving_disabled": False,
                    "auto_start": False,
                    "channels": [
                        {
                            "type": "holding_register",
                            "key": "holding-1",
                            "disabled": False,
                            "address": 0,
                            "channel": 1000,
                            "data_type": "float32",
                            "bytes_swapped": False,
                            "words_swapped": False,
                        },
                        {
                            "type": "input_register",
                            "key": "input-1",
                            "disabled": False,
                            "address": 50,
                            "channel": 2000,
                            "data_type": "int16",
                            "bytes_swapped": False,
                            "words_swapped": False,
                        },
                        {
                            "type": "coil",
                            "key": "coil-1",
                            "disabled": False,
                            "address": 0,
                            "channel": 3000,
                        },
                        {
                            "type": "discrete_input",
                            "key": "discrete-1",
                            "disabled": False,
                            "address": 0,
                            "channel": 4000,
                        },
                    ],
                },
            },
        ],
    )
    def test_parse_modbus_read_task(self, test_data: dict[str, object]) -> None:
        """Test that ReadConfig can parse various channel configurations."""
        input_data = test_data["data"]
        sy.modbus.ReadConfig.model_validate(input_data)

    @pytest.mark.parametrize("task", [sy.modbus.ReadTask(), sy.modbus.WriteTask()])
    def test_write_bindings_requires_server(
        self, task: sy.modbus.ReadTask | sy.modbus.WriteTask
    ) -> None:
        """Should refuse to bind channels for a task that names no server."""
        with pytest.raises(sy.ValidationError, match="Select a server for the task"):
            untyped(task.write_bindings)(None)

    def test_read_config_defaults(self) -> None:
        """Test that ReadConfig applies the shared task config defaults."""
        config = sy.modbus.ReadConfig(
            device=UUID("9b2e4c71-3a5d-4f8e-b6c2-7d1a0e9f3b25")
        )
        assert config.sample_rate == sy.Rate(10)
        assert config.stream_rate == sy.Rate(5)
        assert config.data_saving_disabled is False
        assert config.auto_start is False
        assert config.channels == []

    def test_read_config_bounds_samples_per_read(self) -> None:
        """Should refuse a read that holds more than 100,000,000 samples, counting
        only the enabled channels."""

        def config(stream_rate: float) -> sy.modbus.ReadConfig:
            return sy.modbus.ReadConfig.model_validate(
                {
                    "sample_rate": 1e9,
                    "stream_rate": stream_rate,
                    "channels": [
                        {"type": "coil", "key": "a", "address": 1},
                        {"type": "coil", "key": "b", "address": 2, "disabled": True},
                        {"type": "coil", "key": "c", "address": 3},
                    ],
                }
            )

        with pytest.raises(ValidationError, match="sample_rate: must be at most"):
            config(19.9)
        assert config(20).stream_rate == sy.Rate(20)

    def test_read_task_auto_key_generation(self) -> None:
        """Test that the ReadTask assigns keys to channels missing one."""
        task = sy.modbus.ReadTask(
            name="test",
            device=UUID("9b2e4c71-3a5d-4f8e-b6c2-7d1a0e9f3b25"),
            channels=[
                sy.modbus.HoldingRegisterReadChannel(
                    type="holding_register",
                    address=0,
                    channel=1234,
                    data_type=sy.DataType.FLOAT32,
                )
            ],
        )
        channel = task.config.channels[0]
        assert channel.key != ""
        assert len(channel.key) > 0

    def test_read_task_address_bounds(self) -> None:
        """Test that address validation works (0-65535)."""
        # Valid address
        sy.modbus.HoldingRegisterReadChannel(
            type="holding_register",
            address=0,
            channel=1234,
            data_type=sy.DataType.FLOAT32,
        )
        sy.modbus.HoldingRegisterReadChannel(
            type="holding_register",
            address=65535,
            channel=1234,
            data_type=sy.DataType.FLOAT32,
        )

        # Invalid addresses
        with pytest.raises(ValidationError):
            sy.modbus.HoldingRegisterReadChannel(
                type="holding_register",
                address=-1,
                channel=1234,
                data_type=sy.DataType.FLOAT32,
            )
        with pytest.raises(ValidationError):
            sy.modbus.HoldingRegisterReadChannel(
                type="holding_register",
                address=65536,
                channel=1234,
                data_type=sy.DataType.FLOAT32,
            )

    def test_register_bit_bounds(self) -> None:
        """Test that a register bit channel takes bits 0 to 15."""
        ch = sy.modbus.InputRegisterBitReadChannel(
            type="input_register_bit", address=3, channel=1234, bit=15
        )
        assert ch.bit == 15
        with pytest.raises(ValidationError):
            sy.modbus.InputRegisterBitReadChannel(
                type="input_register_bit", address=3, channel=1234, bit=16
            )

    def test_string_length_bounds(self) -> None:
        """Test that a string channel holds 1 to 250 characters."""
        for length in (1, 250):
            ch = sy.modbus.InputRegisterStringReadChannel(
                type="input_register_string", address=3, channel=1234, length=length
            )
            assert ch.length == length
        for length in (0, 251):
            with pytest.raises(ValidationError):
                sy.modbus.InputRegisterStringReadChannel(
                    type="input_register_string",
                    address=3,
                    channel=1234,
                    length=length,
                )

    def test_register_channels_default_to_uint16(self) -> None:
        """Test that a register channel without a data type reads uint16."""
        ch = sy.modbus.HoldingRegisterReadChannel(
            type="holding_register", address=0, channel=1234
        )
        assert ch.data_type == "uint16"

    def test_to_payload_serializes_config(self) -> None:
        """Test that to_payload() correctly serializes the config into the payload.

        This is a regression test for the JSONConfigMixin.to_payload() method which
        must serialize self.config into the payload, not just return the internal task.
        """
        task = sy.modbus.ReadTask(
            name="test-payload-serialization",
            device=UUID("c7a3e5f1-2b4d-4e6a-8c9f-0d1e2f3a4b56"),
            sample_rate=50,
            stream_rate=10,
            data_saving_disabled=False,
            auto_start=False,
            channels=[
                sy.modbus.HoldingRegisterReadChannel(
                    type="holding_register",
                    key="holding-reg-1",
                    address=0,
                    channel=1234,
                    data_type=sy.DataType.FLOAT32,
                ),
            ],
        )

        payload = task.to_payload()

        assert payload.config is not None
        assert isinstance(payload.config, dict)
        assert payload.config["sample_rate"] == 50
        assert payload.config["stream_rate"] == 10
        assert payload.config["device"] == "c7a3e5f1-2b4d-4e6a-8c9f-0d1e2f3a4b56"
        assert payload.config["data_saving_disabled"] is False
        assert payload.config["auto_start"] is False
        channels = arr(payload.config, "channels")
        assert len(channels) == 1
        assert obj(channels[0])["address"] == 0
        assert obj(channels[0])["data_type"] == "float32"

    def test_create_and_retrieve_read_task(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        modbus_server: sy.modbus.server.Key,
    ) -> None:
        """Test that ReadTask can be created and retrieved from the database."""
        task = sy.modbus.ReadTask(
            name="test-modbus-read-task",
            device=modbus_server,
            sample_rate=10,
            stream_rate=5,
            data_saving_disabled=True,
            auto_start=False,
            channels=[
                sy.modbus.HoldingRegisterReadChannel(
                    type="holding_register",
                    key="holding-reg-1",
                    address=0,
                    channel=1234,
                    data_type=sy.DataType.FLOAT32,
                ),
                sy.modbus.CoilReadChannel(
                    type="coil",
                    key="coil-1",
                    address=0,
                    channel=5678,
                ),
            ],
        )
        task_targets.attach(task.config)
        created_task = client.tasks.create(
            rack=task_targets.rack,
            name="test-modbus-read-task",
            type="modbus_read",
            config=task.config,
        )
        sy.modbus.ReadTask(created_task)


@pytest.mark.modbus
class TestModbusWriteTask:
    """Tests for Modbus TCP Write Task configuration and validation."""

    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "basic_coil_output",
                "data": {
                    "device": "4f1c2a9e-8d3b-4c6a-9e2f-1b7d5a3c8e04",
                    "auto_start": True,
                    "channels": [
                        {
                            "type": "coil",
                            "key": "coil-cmd-1",
                            "disabled": False,
                            "address": 0,
                            "channel": 1234,
                        },
                    ],
                },
            },
            {
                "name": "holding_register_output",
                "data": {
                    "device": "4f1c2a9e-8d3b-4c6a-9e2f-1b7d5a3c8e04",
                    "auto_start": False,
                    "channels": [
                        {
                            "type": "holding_register",
                            "key": "hold-cmd-1",
                            "disabled": False,
                            "address": 100,
                            "channel": 5678,
                            "data_type": "float32",
                            "bytes_swapped": False,
                            "words_swapped": True,
                        },
                    ],
                },
            },
            {
                "name": "mixed_outputs",
                "data": {
                    "device": "4f1c2a9e-8d3b-4c6a-9e2f-1b7d5a3c8e04",
                    "auto_start": True,
                    "channels": [
                        {
                            "type": "coil",
                            "key": "coil-cmd-1",
                            "disabled": False,
                            "address": 0,
                            "channel": 1000,
                        },
                        {
                            "type": "coil",
                            "key": "coil-cmd-2",
                            "disabled": True,
                            "address": 1,
                            "channel": 2000,
                        },
                        {
                            "type": "holding_register",
                            "key": "hold-cmd-1",
                            "disabled": False,
                            "address": 0,
                            "channel": 3000,
                            "data_type": "int16",
                            "bytes_swapped": False,
                            "words_swapped": False,
                        },
                        {
                            "type": "holding_register",
                            "key": "hold-cmd-2",
                            "disabled": False,
                            "address": 10,
                            "channel": 4000,
                            "data_type": "uint32",
                            "bytes_swapped": True,
                            "words_swapped": False,
                        },
                    ],
                },
            },
        ],
    )
    def test_parse_modbus_write_task(self, test_data: dict[str, object]) -> None:
        """Test that WriteConfig can parse various channel configurations."""
        input_data = test_data["data"]
        sy.modbus.WriteConfig.model_validate(input_data)

    def test_write_task_disabled_channels(self) -> None:
        """Test that disabled channels are handled correctly."""
        config = sy.modbus.WriteConfig(
            device=UUID("9b2e4c71-3a5d-4f8e-b6c2-7d1a0e9f3b25"),
            auto_start=False,
            channels=[
                sy.modbus.CoilWriteChannel(
                    type="coil",
                    key="coil-1",
                    address=0,
                    channel=1234,
                    disabled=False,
                ),
                sy.modbus.CoilWriteChannel(
                    type="coil",
                    key="coil-2",
                    address=1,
                    channel=5678,
                    disabled=True,
                ),
            ],
        )
        assert len(config.channels) == 2
        assert config.channels[0].disabled is False
        assert config.channels[1].disabled is True

    def test_write_channel_auto_key_generation(self) -> None:
        """Test that the WriteTask assigns keys to channels missing one."""
        task = sy.modbus.WriteTask(
            name="test",
            device=UUID("9b2e4c71-3a5d-4f8e-b6c2-7d1a0e9f3b25"),
            channels=[
                sy.modbus.CoilWriteChannel(
                    type="coil",
                    address=0,
                    channel=1234,
                )
            ],
        )
        channel = task.config.channels[0]
        assert channel.key != ""
        assert len(channel.key) > 0

    def test_to_payload_serializes_config(self) -> None:
        """Test that to_payload() correctly serializes the config into the payload.

        This is a regression test for the JSONConfigMixin.to_payload() method which
        must serialize self.config into the payload, not just return the internal task.
        """
        task = sy.modbus.WriteTask(
            name="test-payload-serialization",
            device=UUID("c7a3e5f1-2b4d-4e6a-8c9f-0d1e2f3a4b56"),
            auto_start=False,
            channels=[
                sy.modbus.CoilWriteChannel(
                    type="coil",
                    key="coil-1",
                    address=5,
                    channel=1234,
                ),
            ],
        )

        payload = task.to_payload()

        assert payload.config is not None
        assert isinstance(payload.config, dict)
        assert payload.config["device"] == "c7a3e5f1-2b4d-4e6a-8c9f-0d1e2f3a4b56"
        assert payload.config["auto_start"] is False
        channels = arr(payload.config, "channels")
        assert len(channels) == 1
        assert obj(channels[0])["address"] == 5

    def test_create_and_retrieve_write_task(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        modbus_server: sy.modbus.server.Key,
    ) -> None:
        """Test that WriteTask can be created and retrieved from the database."""
        task = sy.modbus.WriteTask(
            name="test-modbus-write-task",
            device=modbus_server,
            auto_start=False,
            channels=[
                sy.modbus.CoilWriteChannel(
                    type="coil",
                    key="coil-cmd-1",
                    address=0,
                    channel=1234,
                ),
                sy.modbus.HoldingRegisterWriteChannel(
                    type="holding_register",
                    key="hold-cmd-1",
                    address=0,
                    channel=5678,
                    data_type=sy.DataType.FLOAT32,
                ),
            ],
        )
        task_targets.attach(task.config)
        created_task = client.tasks.create(
            rack=task_targets.rack,
            name="test-modbus-write-task",
            type="modbus_write",
            config=task.config,
        )
        sy.modbus.WriteTask(created_task)

    def test_write_task_serialization_round_trip(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        modbus_server: sy.modbus.server.Key,
    ) -> None:
        """Test that task can be serialized and deserialized correctly."""
        original_task = sy.modbus.WriteTask(
            name="test-round-trip",
            device=modbus_server,
            auto_start=False,
            channels=[
                sy.modbus.CoilWriteChannel(
                    type="coil",
                    key="coil-cmd-1",
                    address=0,
                    channel=1234,
                    disabled=False,
                ),
                sy.modbus.HoldingRegisterWriteChannel(
                    type="holding_register",
                    key="hold-cmd-1",
                    address=10,
                    channel=5678,
                    data_type=sy.DataType.INT16,
                    bytes_swapped=True,
                    words_swapped=False,
                    disabled=True,
                ),
            ],
        )

        task_targets.attach(original_task.config)
        created_task = client.tasks.create(
            rack=task_targets.rack,
            name="test-round-trip",
            type="modbus_write",
            config=original_task.config,
        )

        retrieved_task = sy.modbus.WriteTask(created_task)

        assert retrieved_task.config.device == original_task.config.device
        assert retrieved_task.config.auto_start == original_task.config.auto_start
        assert len(retrieved_task.config.channels) == len(original_task.config.channels)

        for orig_ch, retr_ch in zip(
            original_task.config.channels, retrieved_task.config.channels, strict=True
        ):
            assert retr_ch.key == orig_ch.key
            assert retr_ch.address == orig_ch.address
            assert retr_ch.channel == orig_ch.channel
            assert retr_ch.disabled == orig_ch.disabled
            if isinstance(orig_ch, sy.modbus.HoldingRegisterWriteChannel):
                assert isinstance(retr_ch, sy.modbus.HoldingRegisterWriteChannel)
                assert retr_ch.data_type == orig_ch.data_type
                assert retr_ch.bytes_swapped == orig_ch.bytes_swapped
                assert retr_ch.words_swapped == orig_ch.words_swapped

    def test_register_channel_without_override_follows_device(
        self,
        client: sy.Synnax,
        task_targets: TaskTargets,
        modbus_server: sy.modbus.server.Key,
    ) -> None:
        """A register channel left unset keeps no swap fields, so the device's order
        applies, while an explicit False survives as an override."""
        task = sy.modbus.WriteTask(
            name="test-swap-inherit",
            device=modbus_server,
            channels=[
                sy.modbus.HoldingRegisterWriteChannel(
                    key="inherit",
                    address=0,
                    channel=1234,
                    data_type=sy.DataType.FLOAT32,
                ),
                sy.modbus.HoldingRegisterWriteChannel(
                    key="override",
                    address=2,
                    channel=5678,
                    data_type=sy.DataType.FLOAT32,
                    bytes_swapped=False,
                ),
            ],
        )
        task_targets.attach(task.config)
        created = client.tasks.create(
            rack=task_targets.rack,
            name="test-swap-inherit",
            type="modbus_write",
            config=task.config,
        )
        inherit, override = sy.modbus.WriteTask(created).config.channels
        assert isinstance(inherit, sy.modbus.HoldingRegisterWriteChannel)
        assert isinstance(override, sy.modbus.HoldingRegisterWriteChannel)
        assert inherit.bytes_swapped is None
        assert inherit.words_swapped is None
        assert override.bytes_swapped is False
        assert override.words_swapped is None


@pytest.mark.modbus
class TestModbusBindings:
    """Tests that configuring a task binds its channels on the typed server."""

    @staticmethod
    def _channels(
        client: sy.Synnax, count: int, data_type: sy.DataType = sy.DataType.UINT16
    ) -> tuple[sy.Channel, list[sy.Channel]]:
        suffix = random_name()
        index = client.channels.create(
            name=f"modbus_time_{suffix}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        chs = [
            client.channels.create(
                name=f"modbus_{i}_{suffix}", data_type=data_type, index=index.key
            )
            for i in range(count)
        ]
        return index, chs

    def test_read_task_binds_registers(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should bind each read channel to its register value."""
        _, chs = self._channels(client, 2)
        task = sy.modbus.ReadTask(
            device=modbus_server,
            channels=[
                sy.modbus.InputRegisterReadChannel(
                    channel=chs[0].key, address=0, data_type=sy.DataType.UINT8
                ),
                sy.modbus.HoldingRegisterReadChannel(
                    channel=chs[1].key, address=5, data_type=sy.DataType.UINT16
                ),
            ],
        )
        task.write_bindings(client._transport.unary)
        srv = client.modbus.servers.retrieve(modbus_server)
        assert srv.reads == [
            sy.modbus.server.Read(
                key=srv.reads[0].key,
                location=sy.modbus.server.InputRegisterLocation(
                    address=0,
                    value=sy.modbus.server.WholeValue(data_type="uint8"),
                ),
                channel=chs[0].key,
            ),
            sy.modbus.server.Read(
                key=srv.reads[1].key,
                location=sy.modbus.server.HoldingRegisterLocation(
                    address=5,
                    value=sy.modbus.server.WholeValue(data_type="uint16"),
                ),
                channel=chs[1].key,
            ),
        ]

    def test_write_task_binds_coils_and_registers(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should bind each command channel to its coil or register value."""
        _, chs = self._channels(client, 2, sy.DataType.FLOAT32)
        task = sy.modbus.WriteTask(
            device=modbus_server,
            channels=[
                sy.modbus.CoilWriteChannel(channel=chs[0].key, address=10),
                sy.modbus.HoldingRegisterWriteChannel(
                    channel=chs[1].key, address=20, data_type=sy.DataType.FLOAT32
                ),
            ],
        )
        task.write_bindings(client._transport.unary)
        srv = client.modbus.servers.retrieve(modbus_server)
        assert srv.writes == [
            sy.modbus.server.Write(
                key=srv.writes[0].key,
                location=sy.modbus.server.CoilWriteLocation(address=10),
                channel=chs[0].key,
            ),
            sy.modbus.server.Write(
                key=srv.writes[1].key,
                location=sy.modbus.server.HoldingRegisterWriteLocation(
                    address=20,
                    value=sy.modbus.server.WholeWriteValue(data_type="float32"),
                ),
                channel=chs[1].key,
            ),
        ]

    def test_bits_and_strings(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should bind two bits of one register to two channels, and a string to its
        length."""
        _, chs = self._channels(client, 3)
        sy.modbus.ReadTask(
            device=modbus_server,
            channels=[
                sy.modbus.HoldingRegisterBitReadChannel(
                    channel=chs[0].key, address=4, bit=0
                ),
                sy.modbus.HoldingRegisterBitReadChannel(
                    channel=chs[1].key, address=4, bit=9
                ),
                sy.modbus.InputRegisterStringReadChannel(
                    channel=chs[2].key, address=8, length=3
                ),
            ],
        ).write_bindings(client._transport.unary)
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [r.location for r in srv.reads] == [
            sy.modbus.server.HoldingRegisterLocation(
                address=4, value=sy.modbus.server.BitValue(bit=0)
            ),
            sy.modbus.server.HoldingRegisterLocation(
                address=4, value=sy.modbus.server.BitValue(bit=9)
            ),
            sy.modbus.server.InputRegisterLocation(
                address=8, value=sy.modbus.server.StringValue(length=3)
            ),
        ]

    def test_rebind_replaces_binding(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should replace the binding of the same channel and of the same value."""
        _, chs = self._channels(client, 2)

        def bind(ch: sy.Channel, address: int) -> None:
            sy.modbus.WriteTask(
                device=modbus_server,
                channels=[
                    sy.modbus.HoldingRegisterWriteChannel(
                        channel=ch.key, address=address
                    )
                ],
            ).write_bindings(client._transport.unary)

        bind(chs[0], 1)
        bind(chs[0], 2)
        bind(chs[1], 2)
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [(w.channel, w.location.address) for w in srv.writes] == [
            (chs[1].key, 2)
        ]

    def test_reads_of_one_value_at_two_indexes(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should keep the read of another index at the same value."""
        _, fast = self._channels(client, 1)
        _, slow = self._channels(client, 1)
        for ch in (fast[0], slow[0]):
            sy.modbus.ReadTask(
                device=modbus_server,
                channels=[
                    sy.modbus.HoldingRegisterReadChannel(channel=ch.key, address=3)
                ],
            ).write_bindings(client._transport.unary)
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [r.channel for r in srv.reads] == [fast[0].key, slow[0].key]

    def test_reads_of_one_value_into_two_virtual_channels(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should keep the read of another virtual channel at the same value."""
        first, second = (
            client.channels.create(
                name=random_name(), data_type=sy.DataType.UINT16, virtual=True
            )
            for _ in range(2)
        )
        for ch in (first, second):
            sy.modbus.ReadTask(
                device=modbus_server,
                channels=[
                    sy.modbus.HoldingRegisterReadChannel(channel=ch.key, address=3)
                ],
            ).write_bindings(client._transport.unary)
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [r.channel for r in srv.reads] == [first.key, second.key]

    def test_rebind_replaces_read_with_swap_override(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should replace the read of the same value and index when the stored read
        carries swap overrides."""
        _, chs = self._channels(client, 2)
        stored = sy.modbus.server.Read(
            location=sy.modbus.server.HoldingRegisterLocation(
                address=3,
                value=sy.modbus.server.WholeValue(
                    data_type="uint16", bytes_swapped=True
                ),
            ),
            channel=chs[0].key,
        )
        client.modbus.servers.dispatch(
            modbus_server,
            sy.modbus.server.set(
                sy.modbus.server.SetPayload(
                    path=["reads"], value=[stored.model_dump(mode="json")]
                )
            ),
        )
        sy.modbus.ReadTask(
            device=modbus_server,
            channels=[
                sy.modbus.HoldingRegisterReadChannel(channel=chs[1].key, address=3)
            ],
        ).write_bindings(client._transport.unary)
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [r.channel for r in srv.reads] == [chs[1].key]
        assert srv.reads[0].location == sy.modbus.server.HoldingRegisterLocation(
            address=3, value=sy.modbus.server.WholeValue(data_type="uint16")
        )

    def test_bind_keeps_channel_swaps(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should store the swap overrides of the task channel on the read."""
        _, chs = self._channels(client, 2)
        sy.modbus.ReadTask(
            device=modbus_server,
            channels=[
                sy.modbus.HoldingRegisterReadChannel(
                    channel=chs[0].key,
                    address=3,
                    data_type=sy.DataType.UINT32,
                    bytes_swapped=True,
                    words_swapped=False,
                ),
                sy.modbus.InputRegisterStringReadChannel(
                    channel=chs[1].key, address=7, length=4, bytes_swapped=True
                ),
            ],
        ).write_bindings(client._transport.unary)
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [r.location for r in srv.reads] == [
            sy.modbus.server.HoldingRegisterLocation(
                address=3,
                value=sy.modbus.server.WholeValue(
                    data_type="uint32", bytes_swapped=True, words_swapped=False
                ),
            ),
            sy.modbus.server.InputRegisterLocation(
                address=7,
                value=sy.modbus.server.StringValue(length=4, bytes_swapped=True),
            ),
        ]

    def test_rebind_replaces_overlapping_writes(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should replace a write that sets an address of the new write, and keep a
        write of another bit of the same register."""
        _, chs = self._channels(client, 4, sy.DataType.FLOAT32)

        def bind(channel: sy.modbus.WriteChannel) -> None:
            sy.modbus.WriteTask(
                device=modbus_server, channels=[channel]
            ).write_bindings(client._transport.unary)

        bind(
            sy.modbus.HoldingRegisterWriteChannel(
                channel=chs[0].key, address=20, data_type=sy.DataType.FLOAT32
            )
        )
        bind(sy.modbus.HoldingRegisterWriteChannel(channel=chs[1].key, address=21))
        bind(
            sy.modbus.HoldingRegisterBitWriteChannel(
                channel=chs[2].key, address=21, bit=0
            )
        )
        bind(
            sy.modbus.HoldingRegisterBitWriteChannel(
                channel=chs[3].key, address=21, bit=1
            )
        )
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [w.channel for w in srv.writes] == [chs[2].key, chs[3].key]

    def test_concurrent_reads_keep_both(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should keep the reads of two tasks that deploy from copies of the server
        that hold neither."""
        _, chs = self._channels(client, 2)
        first, second = (
            sy.modbus.ReadTask(
                device=modbus_server,
                channels=[
                    sy.modbus.HoldingRegisterReadChannel(channel=ch.key, address=i)
                ],
            )
            for i, ch in enumerate(chs)
        )
        unary = client._transport.unary
        second.write_bindings(
            InterleavedClient(unary, lambda: first.write_bindings(unary))
        )
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [r.channel for r in srv.reads] == [ch.key for ch in chs]

    def test_concurrent_writes_keep_both(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should keep the writes of two tasks that deploy from copies of the server
        that hold neither."""
        _, chs = self._channels(client, 2)
        first, second = (
            sy.modbus.WriteTask(
                device=modbus_server,
                channels=[
                    sy.modbus.HoldingRegisterWriteChannel(channel=ch.key, address=i)
                ],
            )
            for i, ch in enumerate(chs)
        )
        unary = client._transport.unary
        second.write_bindings(
            InterleavedClient(unary, lambda: first.write_bindings(unary))
        )
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [w.channel for w in srv.writes] == [ch.key for ch in chs]

    def test_concurrent_reads_of_one_value(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should keep both reads when two tasks bind one value to two channels of one
        index at once."""
        _, chs = self._channels(client, 2)
        first, second = (
            sy.modbus.ReadTask(
                device=modbus_server,
                channels=[
                    sy.modbus.HoldingRegisterReadChannel(channel=ch.key, address=3)
                ],
            )
            for ch in chs
        )
        unary = client._transport.unary
        second.write_bindings(
            InterleavedClient(unary, lambda: first.write_bindings(unary))
        )
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [r.channel for r in srv.reads] == [ch.key for ch in chs]

    def test_read_keeps_a_read_the_caller_cannot_retrieve(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should keep a read of the same value and index whose channel the caller
        cannot retrieve."""
        _, (hidden, own) = self._channels(client, 2)
        hidden_task, own_task = (
            sy.modbus.ReadTask(
                device=modbus_server,
                channels=[
                    sy.modbus.HoldingRegisterReadChannel(channel=ch.key, address=3)
                ],
            )
            for ch in (hidden, own)
        )
        hidden_task.write_bindings(client._transport.unary)
        role = client.access.roles.create(sy.Role(name=random_name()))
        client.access.policies.create(
            [
                sy.Policy(
                    name="own",
                    objects=[own.resource_id],
                    actions=["retrieve"],
                    role=role.key,
                ),
                sy.Policy(
                    name="server",
                    objects=[sy.modbus.server.resource_id(modbus_server)],
                    actions=["retrieve", "update"],
                    role=role.key,
                ),
            ]
        )
        _, user_client = create_user_client(client, role.key)
        try:
            own_task.write_bindings(user_client._transport.unary)
        finally:
            user_client.close()
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [r.channel for r in srv.reads] == [hidden.key, own.key]

    def test_concurrent_reads_of_one_channel(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should raise a ValidationError, and keep the first read, when two tasks bind
        one channel to different values at once."""
        _, (ch,) = self._channels(client, 1)
        first, second = (
            sy.modbus.ReadTask(
                device=modbus_server,
                channels=[
                    sy.modbus.HoldingRegisterReadChannel(channel=ch.key, address=i)
                ],
            )
            for i in range(2)
        )
        unary = client._transport.unary
        with pytest.raises(sy.ValidationError, match="must be unique"):
            second.write_bindings(
                InterleavedClient(unary, lambda: first.write_bindings(unary))
            )
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [(r.channel, r.location.address) for r in srv.reads] == [(ch.key, 0)]

    def test_concurrent_move_keeps_the_moved_write(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should keep a write that another task moves while a deploy takes its old
        address."""
        _, chs = self._channels(client, 2)
        unary = client._transport.unary

        def task(ch: sy.Channel, address: int) -> sy.modbus.WriteTask:
            return sy.modbus.WriteTask(
                device=modbus_server,
                channels=[
                    sy.modbus.HoldingRegisterWriteChannel(
                        channel=ch.key, address=address
                    )
                ],
            )

        task(chs[0], 1).write_bindings(unary)
        move = task(chs[0], 2)
        task(chs[1], 1).write_bindings(
            InterleavedClient(unary, lambda: move.write_bindings(unary))
        )
        srv = client.modbus.servers.retrieve(modbus_server)
        assert [(w.channel, w.location.address) for w in srv.writes] == [
            (chs[0].key, 2),
            (chs[1].key, 1),
        ]

    def test_redeploy_sends_nothing(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should not dispatch when the server holds each binding under another key."""
        _, chs = self._channels(client, 2)
        location: dict[str, JsonValue] = {"table": "coil", "address": 1}
        client.modbus.servers.dispatch(
            modbus_server,
            [
                sy.modbus.server.insert(
                    sy.modbus.server.InsertPayload(
                        path=["reads"],
                        value={
                            "key": "read",
                            "location": location,
                            "channel": chs[0].key,
                        },
                    )
                ),
                sy.modbus.server.insert(
                    sy.modbus.server.InsertPayload(
                        path=["writes"],
                        value={
                            "key": "write",
                            "location": location,
                            "channel": chs[1].key,
                        },
                    )
                ),
            ],
        )
        dispatches: list[None] = []
        unary = client._transport.unary
        sy.modbus.ReadTask(
            device=modbus_server,
            channels=[sy.modbus.CoilReadChannel(channel=chs[0].key, address=1)],
        ).write_bindings(InterleavedClient(unary, lambda: dispatches.append(None)))
        sy.modbus.WriteTask(
            device=modbus_server,
            channels=[sy.modbus.CoilWriteChannel(channel=chs[1].key, address=1)],
        ).write_bindings(InterleavedClient(unary, lambda: dispatches.append(None)))
        assert dispatches == []

    def test_skips_unset_channels(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should not bind a channel that the task has not set."""
        sy.modbus.ReadTask(
            device=modbus_server,
            channels=[sy.modbus.CoilReadChannel(address=1)],
        ).write_bindings(client._transport.unary)
        assert client.modbus.servers.retrieve(modbus_server).reads == []

    def test_read_of_missing_channel(
        self, client: sy.Synnax, modbus_server: sy.modbus.server.Key
    ) -> None:
        """Should raise a NotFoundError when a read channel does not exist."""
        task = sy.modbus.ReadTask(
            device=modbus_server,
            channels=[sy.modbus.CoilReadChannel(channel=999_999_999, address=1)],
        )
        with pytest.raises(sy.NotFoundError):
            task.write_bindings(client._transport.unary)


@pytest.mark.modbus
class TestModbusServerResource:
    """Tests for the typed Modbus server resource."""

    KEY = UUID("11111111-1111-4111-8111-111111111111")
    SERVER: ClassVar[dict[str, Any]] = {
        "rack": 1,
        "name": "PLC",
        "connection": {"transport": "tcp", "address": {"host": "plc"}},
    }

    def test_applies_the_tcp_defaults(self) -> None:
        """Should parse a TCP server and fill in its defaults."""
        server = sy.modbus.server.Server.model_validate(self.SERVER)
        assert isinstance(server.connection, sy.modbus.server.TCPConnection)
        assert server.connection.address.port is None
        assert server.connection.unit_id == 255
        assert server.connection.timeout == sy.TimeSpan.SECOND
        assert server.request_policy.max_read_registers == 125
        assert server.request_policy.max_write_bits == 1968
        assert (
            server.request_policy.write_function
            == sy.modbus.server.WRITE_FUNCTION_MULTIPLE
        )
        assert server.reads == []
        assert server.writes == []

    def test_parses_bindings(self) -> None:
        """Should parse reads and writes that bind locations to channels."""
        server = sy.modbus.server.Server.model_validate(
            {
                **self.SERVER,
                "reads": [
                    {
                        "location": {
                            "table": "holding_register",
                            "address": 5,
                            "value": {"type": "whole", "data_type": "float32"},
                        },
                        "channel": 4,
                    },
                    {
                        "location": {
                            "table": "input_register",
                            "address": 6,
                            "value": {"type": "string", "length": 8},
                        },
                        "channel": 5,
                    },
                ],
                "writes": [{"location": {"table": "coil", "address": 1}, "channel": 6}],
            }
        )
        location = server.reads[0].location
        assert isinstance(location, sy.modbus.server.HoldingRegisterLocation)
        assert isinstance(location.value, sy.modbus.server.WholeValue)
        assert location.value.data_type == "float32"
        assert location.value.words_swapped is None
        string = server.reads[1].location
        assert isinstance(string, sy.modbus.server.InputRegisterLocation)
        assert isinstance(string.value, sy.modbus.server.StringValue)
        assert string.value.length == 8
        assert server.writes[0].location.table == "coil"

    def test_applies_the_rtu_defaults(self) -> None:
        """Should parse an RTU server and fill in its line defaults."""
        server = sy.modbus.server.Server.model_validate(
            {**self.SERVER, "connection": {"transport": "rtu", "serial_port": "COM3"}}
        )
        assert isinstance(server.connection, sy.modbus.server.RtuConnection)
        assert server.connection.baud_rate == 19200
        assert server.connection.parity == sy.modbus.server.PARITY_EVEN
        assert server.connection.stop_bits == sy.modbus.server.StopBits.one
        assert server.connection.unit_id == 1

    @pytest.mark.parametrize(
        "connection",
        [
            {"address": {"host": "plc", "port": 502}},
            {"transport": "tcp", "address": {"host": "plc"}, "timeout": 1},
            {"transport": "rtu", "serial_port": "COM3", "parity": "mark"},
            {"transport": "rtu", "serial_port": "COM3", "baud_rate": 14400},
            {"transport": "rtu", "serial_port": "COM3", "unit_id": 248},
            {"transport": "rtu", "serial_port": "COM3", "stop_bits": 3},
            {"transport": "tcp", "address": {"host": "plc", "port": 0}},
        ],
    )
    def test_rejects_an_invalid_connection(self, connection: dict[str, Any]) -> None:
        """Should reject a missing transport, a zero timeout, an unknown parity, an
        RTU unit above 247, three stop bits, and port 0."""
        with pytest.raises(ValidationError):
            sy.modbus.server.Server.model_validate(
                {**self.SERVER, "connection": connection}
            )

    @pytest.mark.parametrize(
        "location",
        [
            {"table": "discrete_input", "address": 0},
            {"table": "input_register", "address": 0, "value": {"type": "bit"}},
            {
                "table": "holding_register",
                "address": 0,
                "value": {"type": "string", "length": 4},
            },
        ],
    )
    def test_rejects_a_read_only_write(self, location: dict[str, Any]) -> None:
        """Should reject a write to a read-only table or of a string."""
        with pytest.raises(ValidationError):
            sy.modbus.server.Server.model_validate(
                {**self.SERVER, "writes": [{"location": location, "channel": 1}]}
            )

    def test_resource_id(self) -> None:
        """Should name the server by its key under the modbus_server type."""
        assert sy.modbus.server.resource_id(self.KEY).type == "modbus_server"
        assert sy.modbus.server.resource_id(self.KEY).key == str(self.KEY)
