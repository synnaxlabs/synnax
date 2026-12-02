#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import ClassVar
from uuid import UUID

import pytest
from pydantic import BaseModel, ValidationError

import synnax as sy
from tests.json_value import arr, obj
from tests.task_targets import TaskTargets

SLAVE_KEY = UUID("5e6f7081-92a3-44b5-8d6e-7f8091021324")
SLAVE_DEVICE_KEY = UUID("6f708192-a3b4-45c6-9e7f-809102132435")
SLAVE_1 = UUID("708192a3-b4c5-46d7-8f80-910213243546")
SLAVE_2 = UUID("8192a3b4-c5d6-47e8-9091-021324354657")


@pytest.mark.ethercat
class TestEtherCATReadTask:
    """Tests for EtherCAT Read Task configuration and validation."""

    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "entry_input_channel",
                "data": {
                    "sample_rate": 1000,
                    "stream_rate": 100,
                    "data_saving_disabled": False,
                    "auto_start": False,
                    "channels": [
                        {
                            "type": "entry",
                            "key": "entry-input-1",
                            "disabled": False,
                            "device": SLAVE_DEVICE_KEY,
                            "index": 0x6064,
                            "sub_index": 0,
                            "data_type": "int32",
                            "channel": 1234,
                        },
                    ],
                },
            },
            {
                "name": "unresolved_input_channel",
                "data": {
                    "sample_rate": 500,
                    "stream_rate": 50,
                    "data_saving_disabled": True,
                    "auto_start": True,
                    "channels": [
                        {
                            "type": "unresolved",
                            "key": "unresolved-input-1",
                            "disabled": False,
                            "device": SLAVE_DEVICE_KEY,
                            "pdo": "Input",
                            "channel": 5678,
                        },
                    ],
                },
            },
            {
                "name": "mixed_channels",
                "data": {
                    "sample_rate": 2000,
                    "stream_rate": 200,
                    "data_saving_disabled": False,
                    "auto_start": False,
                    "channels": [
                        {
                            "type": "entry",
                            "key": "entry-1",
                            "disabled": False,
                            "device": SLAVE_1,
                            "index": 0x6064,
                            "sub_index": 0,
                            "data_type": "int32",
                            "channel": 1000,
                        },
                        {
                            "type": "unresolved",
                            "key": "unresolved-1",
                            "disabled": True,
                            "device": SLAVE_2,
                            "pdo": "Input",
                            "channel": 2000,
                        },
                    ],
                },
            },
        ],
    )
    def test_parse_ethercat_read_task(self, test_data: dict[str, object]) -> None:
        """Test that ReadConfig can parse various channel configurations."""
        sy.ethercat.ReadConfig.model_validate(test_data["data"])

    def test_parse_discriminates_by_type(self) -> None:
        """Should parse each channel into the class named by its type."""
        config = sy.ethercat.ReadConfig.model_validate(
            {
                "channels": [
                    {
                        "type": "entry",
                        "index": 0x6000,
                        "sub_index": 1,
                        "data_type": "uint8",
                    },
                    {"type": "unresolved", "pdo": "Input"},
                ]
            }
        )
        assert isinstance(config.channels[0], sy.ethercat.EntryReadChannel)
        assert isinstance(config.channels[1], sy.ethercat.UnresolvedReadChannel)

    def test_read_config_defaults(self) -> None:
        """Test that ReadConfig applies the shared task config defaults."""
        config = sy.ethercat.ReadConfig()
        assert config.sample_rate == sy.Rate(10)
        assert config.stream_rate == sy.Rate(5)
        assert config.data_saving_disabled is False
        assert config.auto_start is False
        assert config.channels == []

    def test_read_task_auto_key_generation(self) -> None:
        """Test that the ReadTask assigns keys to channels missing one."""
        task = sy.ethercat.ReadTask(
            name="test",
            channels=[
                sy.ethercat.EntryReadChannel(
                    device=SLAVE_KEY,
                    index=0x6064,
                    sub_index=0,
                    data_type=sy.DataType.INT32,
                    channel=1234,
                )
            ],
        )
        assert task.config.channels[0].key != ""

    def test_read_task_startup_parameters(self) -> None:
        """Should send the startup parameters of each slave in the task config."""
        task = sy.ethercat.ReadTask(
            name="test",
            startup_parameters=[
                sy.ethercat.SlaveStartupParameters(
                    device=SLAVE_KEY,
                    parameters=[
                        sy.ethercat.StartupParameter(
                            index=0x8040,
                            sub_index=3,
                            data_type=sy.DataType.UINT16,
                            value=2,
                        )
                    ],
                )
            ],
        )
        assert task.config.model_dump(mode="json")["startup_parameters"] == [
            {
                "device": str(SLAVE_KEY),
                "parameters": [
                    {
                        "index": 0x8040,
                        "sub_index": 3,
                        "data_type": "uint16",
                        "value": 2,
                        "name": "",
                    }
                ],
            }
        ]

    def test_entry_channel_scale_defaults_to_none(self) -> None:
        """Should leave an entry channel unscaled unless a scale is given."""
        ch = sy.ethercat.EntryReadChannel(
            index=0x6000, sub_index=1, data_type=sy.DataType.INT16
        )
        assert isinstance(ch.scale, sy.task.NoneScale)

    @pytest.mark.parametrize(
        ("scale", "cls"),
        [
            ({"type": "linear", "slope": 2.5, "offset": -10}, sy.task.LinearScale),
            (
                {
                    "type": "map",
                    "pre_scaled_min": 4,
                    "pre_scaled_max": 20,
                    "scaled_min": 0,
                    "scaled_max": 100,
                },
                sy.task.MapScale,
            ),
        ],
    )
    def test_entry_channel_scale_round_trip(
        self, scale: dict[str, object], cls: type
    ) -> None:
        """Should parse each scale into the class named by its type and dump it back."""
        ch = sy.ethercat.EntryReadChannel.model_validate(
            {"index": 0x6000, "sub_index": 1, "data_type": "int16", "scale": scale}
        )
        assert isinstance(ch.scale, cls)
        assert ch.model_dump()["scale"] == scale

    @pytest.mark.parametrize(
        "model", [sy.ethercat.EntryReadChannel, sy.ethercat.EntryWriteChannel]
    )
    def test_entry_channel_rejects_an_empty_data_type(
        self, model: type[BaseModel]
    ) -> None:
        """Should reject an entry channel whose data type is empty."""
        with pytest.raises(ValidationError, match="data_type"):
            model.model_validate(
                {
                    "device": SLAVE_KEY,
                    "index": 0x6000,
                    "sub_index": 1,
                    "data_type": "",
                }
            )

    def test_entry_channel_data_type_is_optional(self) -> None:
        """Should leave the data type of an entry channel absent until it is set."""
        ch = sy.ethercat.EntryReadChannel.model_validate(
            {"device": SLAVE_KEY, "index": 0x6000, "sub_index": 1}
        )
        assert ch.data_type is None

    @pytest.mark.parametrize("field", ["index", "sub_index"])
    def test_entry_channel_requires_address(self, field: str) -> None:
        """Should reject an entry channel without its full address."""
        fields = {"index": 0x6000, "sub_index": 1, "data_type": "uint8"}
        del fields[field]
        with pytest.raises(ValidationError):
            sy.ethercat.EntryReadChannel.model_validate({"device": SLAVE_KEY, **fields})

    @pytest.mark.parametrize(
        ("index", "sub_index", "valid"),
        [
            (0, 0, True),
            (65535, 255, True),
            (-1, 0, False),
            (65536, 0, False),
            (0x6064, -1, False),
            (0x6064, 256, False),
        ],
    )
    def test_entry_channel_address_bounds(
        self, index: int, sub_index: int, valid: bool
    ) -> None:
        """Should bound index to uint16 and sub_index to uint8."""

        def build() -> sy.ethercat.EntryReadChannel:
            return sy.ethercat.EntryReadChannel(
                device=SLAVE_KEY,
                index=index,
                sub_index=sub_index,
                data_type=sy.DataType.INT32,
                channel=1234,
            )

        if valid:
            build()
        else:
            with pytest.raises(ValidationError):
                build()

    def test_create_and_retrieve_read_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Test that ReadTask can be created and retrieved from the database."""
        task = sy.ethercat.ReadTask(
            name="test-ethercat-read-task",
            sample_rate=1000,
            stream_rate=100,
            data_saving_disabled=False,
            auto_start=False,
            channels=[
                sy.ethercat.EntryReadChannel(
                    key="entry-input-1",
                    device=SLAVE_DEVICE_KEY,
                    index=0x6064,
                    sub_index=0,
                    data_type=sy.DataType.INT32,
                    channel=1234,
                ),
                sy.ethercat.EntryReadChannel(
                    key="entry-input-2",
                    device=SLAVE_DEVICE_KEY,
                    index=0x6077,
                    sub_index=0,
                    data_type=sy.DataType.INT16,
                    channel=5678,
                ),
            ],
        )
        task_targets.attach(task.config)
        created_task = client.tasks.create(
            rack=task_targets.rack,
            name="test-ethercat-read-task",
            type="ethercat_read",
            config=task.config.model_dump(),
        )
        sy.ethercat.ReadTask(created_task)


@pytest.mark.ethercat
class TestEtherCATWriteTask:
    """Tests for EtherCAT Write Task configuration and validation."""

    @pytest.mark.parametrize(
        "test_data",
        [
            {
                "name": "entry_output_channel",
                "data": {
                    "state_rate": 10.0,
                    "execution_rate": 1000.0,
                    "data_saving_disabled": False,
                    "auto_start": False,
                    "channels": [
                        {
                            "type": "entry",
                            "key": "entry-output-1",
                            "disabled": False,
                            "device": SLAVE_DEVICE_KEY,
                            "index": 0x60FF,
                            "sub_index": 0,
                            "data_type": "int32",
                            "cmd_channel": 1234,
                            "state_channel": 5678,
                        },
                    ],
                },
            },
            {
                "name": "unresolved_output_channel",
                "data": {
                    "state_rate": 5.0,
                    "execution_rate": 500.0,
                    "data_saving_disabled": True,
                    "auto_start": True,
                    "channels": [
                        {
                            "type": "unresolved",
                            "key": "unresolved-output-1",
                            "disabled": False,
                            "device": SLAVE_DEVICE_KEY,
                            "pdo": "Output",
                            "cmd_channel": 1234,
                            "state_channel": 0,
                        },
                    ],
                },
            },
        ],
    )
    def test_parse_ethercat_write_task(self, test_data: dict[str, object]) -> None:
        """Test that WriteConfig can parse various channel configurations."""
        sy.ethercat.WriteConfig.model_validate(test_data["data"])

    def test_write_config_defaults(self) -> None:
        """Test that WriteConfig applies the shared task config defaults."""
        config = sy.ethercat.WriteConfig()
        assert config.state_rate == sy.Rate(25)
        assert config.execution_rate == sy.Rate(1000)
        assert config.data_saving_disabled is False
        assert config.auto_start is False
        assert config.channels == []

    def test_write_task_disabled_channels(self) -> None:
        """Test that disabled channels are handled correctly."""
        config = sy.ethercat.WriteConfig(
            state_rate=sy.Rate(1),
            execution_rate=sy.Rate(1000),
            auto_start=False,
            channels=[
                sy.ethercat.EntryWriteChannel(
                    key="entry-1",
                    device=SLAVE_KEY,
                    index=0x60FF,
                    sub_index=0,
                    data_type=sy.DataType.INT32,
                    cmd_channel=1234,
                    disabled=False,
                ),
                sy.ethercat.EntryWriteChannel(
                    key="entry-2",
                    device=SLAVE_KEY,
                    index=0x607A,
                    sub_index=0,
                    data_type=sy.DataType.INT32,
                    cmd_channel=5678,
                    disabled=True,
                ),
            ],
        )
        assert len(config.channels) == 2
        assert config.channels[0].disabled is False
        assert config.channels[1].disabled is True

    def test_write_channel_auto_key_generation(self) -> None:
        """Test that the WriteTask assigns keys to channels missing one."""
        task = sy.ethercat.WriteTask(
            name="test",
            channels=[
                sy.ethercat.EntryWriteChannel(
                    device=SLAVE_KEY,
                    index=0x60FF,
                    sub_index=0,
                    data_type=sy.DataType.INT32,
                    cmd_channel=1234,
                )
            ],
        )
        assert task.config.channels[0].key != ""

    def test_write_task_state_channel_optional(self) -> None:
        """Test that state_channel is optional (defaults to 0)."""
        channel = sy.ethercat.EntryWriteChannel(
            device=SLAVE_KEY,
            index=0x60FF,
            sub_index=0,
            data_type=sy.DataType.INT32,
            cmd_channel=1234,
        )
        assert channel.state_channel == 0

    def test_create_and_retrieve_write_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Test that WriteTask can be created and retrieved from the database."""
        task = sy.ethercat.WriteTask(
            name="test-ethercat-write-task",
            state_rate=10.0,
            execution_rate=1000.0,
            data_saving_disabled=False,
            auto_start=False,
            channels=[
                sy.ethercat.EntryWriteChannel(
                    key="entry-output-1",
                    device=SLAVE_DEVICE_KEY,
                    index=0x60FF,
                    sub_index=0,
                    data_type=sy.DataType.INT32,
                    cmd_channel=1234,
                    state_channel=5678,
                ),
            ],
        )
        task_targets.attach(task.config)
        created_task = client.tasks.create(
            rack=task_targets.rack,
            name="test-ethercat-write-task",
            type="ethercat_write",
            config=task.config.model_dump(),
        )
        sy.ethercat.WriteTask(created_task)

    def test_write_task_serialization_round_trip(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Test that task can be serialized and deserialized correctly."""
        original_task = sy.ethercat.WriteTask(
            name="test-round-trip",
            state_rate=5.0,
            execution_rate=500.0,
            data_saving_disabled=False,
            auto_start=False,
            channels=[
                sy.ethercat.EntryWriteChannel(
                    key="entry-1",
                    device=SLAVE_1,
                    index=0x60FF,
                    sub_index=0,
                    data_type=sy.DataType.INT32,
                    cmd_channel=1234,
                    state_channel=5678,
                    disabled=False,
                ),
                sy.ethercat.EntryWriteChannel(
                    key="entry-2",
                    device=SLAVE_2,
                    index=0x6040,
                    sub_index=0,
                    data_type=sy.DataType.UINT16,
                    cmd_channel=9012,
                    state_channel=0,
                    disabled=True,
                ),
            ],
        )
        task_targets.attach(original_task.config)
        created_task = client.tasks.create(
            rack=task_targets.rack,
            name="test-round-trip",
            type="ethercat_write",
            config=original_task.config,
        )
        retrieved_task = sy.ethercat.WriteTask(created_task)
        assert retrieved_task.config.state_rate == original_task.config.state_rate
        assert (
            retrieved_task.config.execution_rate == original_task.config.execution_rate
        )
        assert len(retrieved_task.config.channels) == len(original_task.config.channels)
        for orig_ch, retr_ch in zip(
            original_task.config.channels, retrieved_task.config.channels, strict=True
        ):
            assert retr_ch == orig_ch


@pytest.mark.ethercat
class TestEtherCATDevice:
    """Tests for EtherCAT Device configuration."""

    def test_create_device_with_pdos(self, client: sy.Synnax) -> None:
        """Test that Device can be created with PDO definitions."""
        rack = client.racks.retrieve_embedded_rack()

        device = sy.ethercat.Device(
            name="Test Servo Drive",
            network="eth0",
            position=1,
            vendor_id=0x00000002,
            product_code=0x12345678,
            revision=0x00010000,
            serial=12345,
            rack=rack.key,
            input_pdos=[
                sy.ethercat.PDOEntry(
                    name="Position actual value",
                    index=0x6064,
                    sub_index=0,
                    bit_length=32,
                    data_type="int32",
                ),
                sy.ethercat.PDOEntry(
                    name="Velocity actual value",
                    index=0x606C,
                    sub_index=0,
                    bit_length=32,
                    data_type="int32",
                ),
            ],
            output_pdos=[
                sy.ethercat.PDOEntry(
                    name="Target velocity",
                    index=0x60FF,
                    sub_index=0,
                    bit_length=32,
                    data_type="int32",
                ),
            ],
        )

        created_device = client.devices.create(device)
        assert created_device.key != ""
        assert created_device.name == "Test Servo Drive"
        assert created_device.make == "ethercat"
        assert created_device.model == "slave"

        # Verify properties
        props = created_device.properties
        assert props["network"] == "eth0"
        assert props["position"] == 1
        assert props["vendor_id"] == 0x00000002
        assert props["product_code"] == 0x12345678
        inputs = arr(props, "pdos", "inputs")
        outputs = arr(props, "pdos", "outputs")
        assert len(inputs) == 2
        assert len(outputs) == 1
        assert obj(inputs[0])["name"] == "Position actual value"
        assert obj(outputs[0])["name"] == "Target velocity"

    def test_device_auto_key_generation(self) -> None:
        """Test that Device auto-generates key if not provided."""
        device = sy.ethercat.Device(
            rack=1,
            name="Test Device",
            network="eth0",
            position=1,
        )
        assert device.key != ""
        assert len(device.key) > 0

    def test_device_location_format(self) -> None:
        """Test that device location is formatted as network:position."""
        device = sy.ethercat.Device(
            rack=1,
            name="Test Device",
            network="enp3s0",
            position=5,
        )
        assert device.location == "enp3s0:5"

    def test_device_default_position(self) -> None:
        """Test that Device puts the slave at the first bus position by default."""
        device = sy.ethercat.Device(rack=1, name="Test Device", network="eth0")
        assert device.properties["position"] == 1
        assert device.location == "eth0:1"

    def test_device_omits_unset_pdo_names(self) -> None:
        """Test that Device leaves out the PDO name of an entry that has none."""
        device = sy.ethercat.Device(
            rack=1,
            name="Test Device",
            network="eth0",
            position=1,
            input_pdos=[
                sy.ethercat.PDOEntry(
                    name="Input",
                    index=0x6000,
                    sub_index=1,
                    bit_length=1,
                    data_type="uint8",
                ),
                sy.ethercat.PDOEntry(
                    name="Input",
                    pdo_name="Channel 2",
                    index=0x6010,
                    sub_index=1,
                    bit_length=1,
                    data_type="uint8",
                ),
            ],
        )
        inputs = arr(device.properties, "pdos", "inputs")
        assert "pdo_name" not in obj(inputs[0])
        assert obj(inputs[1])["pdo_name"] == "Channel 2"


@pytest.mark.ethercat
class TestPDOEntry:
    """Tests for PDOEntry validation."""

    def test_pdo_entry_valid(self) -> None:
        """Test valid PDOEntry creation."""
        pdo = sy.ethercat.PDOEntry(
            name="Position actual value",
            index=0x6064,
            sub_index=0,
            bit_length=32,
            data_type="int32",
        )
        assert pdo.name == "Position actual value"
        assert pdo.index == 0x6064
        assert pdo.sub_index == 0
        assert pdo.bit_length == 32
        assert pdo.data_type == "int32"

    def test_pdo_entry_index_bounds(self) -> None:
        """Test PDOEntry index validation."""
        # Valid
        sy.ethercat.PDOEntry(
            name="Test",
            index=0,
            sub_index=0,
            bit_length=8,
            data_type="uint8",
        )
        sy.ethercat.PDOEntry(
            name="Test",
            index=65535,
            sub_index=0,
            bit_length=8,
            data_type="uint8",
        )

        # Invalid
        with pytest.raises(ValidationError):
            sy.ethercat.PDOEntry(
                name="Test",
                index=-1,
                sub_index=0,
                bit_length=8,
                data_type="uint8",
            )
        with pytest.raises(ValidationError):
            sy.ethercat.PDOEntry(
                name="Test",
                index=65536,
                sub_index=0,
                bit_length=8,
                data_type="uint8",
            )

    def test_pdo_entry_bit_length_bounds(self) -> None:
        """Test PDOEntry bit_length validation."""
        # Valid
        sy.ethercat.PDOEntry(
            name="Test",
            index=0x6000,
            sub_index=0,
            bit_length=1,
            data_type="uint8",
        )
        sy.ethercat.PDOEntry(
            name="Test",
            index=0x6000,
            sub_index=0,
            bit_length=64,
            data_type="float64",
        )

        # Invalid
        with pytest.raises(ValidationError):
            sy.ethercat.PDOEntry(
                name="Test",
                index=0x6000,
                sub_index=0,
                bit_length=0,
                data_type="uint8",
            )
        with pytest.raises(ValidationError):
            sy.ethercat.PDOEntry(
                name="Test",
                index=0x6000,
                sub_index=0,
                bit_length=65,
                data_type="uint8",
            )


def _create_el1008() -> sy.Device:
    """An EL1008-like slave: eight "Input" entries, one per PDO group."""
    return sy.ethercat.Device(
        rack=1,
        name="EL1008",
        network="eth0",
        position=1,
        input_pdos=[
            sy.ethercat.PDOEntry(
                name="Input",
                pdo_name=f"Channel {i + 1}",
                pdo_index=0x1A00 + i,
                index=0x6000 + 0x10 * i,
                sub_index=1,
                bit_length=1,
                data_type="uint8",
            )
            for i in range(8)
        ],
        output_pdos=[
            sy.ethercat.PDOEntry(
                name="Output",
                pdo_name="Channel 1",
                pdo_index=0x1600,
                index=0x7000,
                sub_index=1,
                bit_length=1,
                data_type="uint8",
            )
        ],
    )


@pytest.mark.ethercat
class TestFindEntry:
    """Tests for resolving a PDO entry name to its address."""

    def test_unique_name(self) -> None:
        """Should resolve a name that only one entry has."""
        entry = sy.ethercat.find_entry(_create_el1008(), "Output", direction="output")
        assert (entry.index, entry.sub_index, entry.data_type) == (
            0x7000,
            1,
            "uint8",
        )

    def test_repeated_name_with_pdo_name(self) -> None:
        """Should pick the entry inside the named PDO group."""
        entry = sy.ethercat.find_entry(_create_el1008(), "Input", pdo_name="Channel 3")
        assert (entry.index, entry.sub_index) == (0x6020, 1)

    def test_repeated_name_alone(self) -> None:
        """Should raise and list every address when the name repeats."""
        found = ", ".join(
            f"0x{0x6000 + 0x10 * i:04X}:01 (Channel {i + 1})" for i in range(8)
        )
        with pytest.raises(sy.MultipleFoundError) as exc:
            sy.ethercat.find_entry(_create_el1008(), "Input")
        assert str(exc.value) == (
            f"input entry 'Input' on module 'EL1008' matches {found}. "
            "Pass pdo_name to pick one"
        )

    def test_unknown_name(self) -> None:
        """Should raise when no entry has the name."""
        with pytest.raises(
            sy.NotFoundError, match=r"^no input entry 'Velocity' on module 'EL1008'$"
        ):
            sy.ethercat.find_entry(_create_el1008(), "Velocity")

    def test_unknown_pdo_name(self) -> None:
        """Should name the PDO when no entry in it has the name."""
        with pytest.raises(
            sy.NotFoundError,
            match=r"^no input entry 'Input' in PDO 'Channel 9' on module 'EL1008'$",
        ):
            sy.ethercat.find_entry(_create_el1008(), "Input", pdo_name="Channel 9")

    def test_wrong_direction(self) -> None:
        """Should only search entries in the given direction."""
        with pytest.raises(
            sy.NotFoundError, match=r"^no input entry 'Output' on module 'EL1008'$"
        ):
            sy.ethercat.find_entry(_create_el1008(), "Output")

    def test_output_with_pdo_name(self) -> None:
        """Should search output entries inside the named PDO group."""
        entry = sy.ethercat.find_entry(
            _create_el1008(), "Output", pdo_name="Channel 1", direction="output"
        )
        assert (entry.index, entry.sub_index) == (0x7000, 1)

    def test_unsupported_entry_elsewhere(self) -> None:
        """Should resolve a name when another entry on the slave fails validation."""
        slave = _create_el1008()
        arr(slave.properties, "pdos", "inputs").append(
            {
                "name": "Raw",
                "index": 0x6100,
                "sub_index": 1,
                "bit_length": 128,
                "data_type": "uint8",
            }
        )
        entry = sy.ethercat.find_entry(slave, "Input", pdo_name="Channel 2")
        assert (entry.index, entry.sub_index) == (0x6010, 1)

    def test_repeated_address(self) -> None:
        """Should resolve once when groups repeat the same object."""
        slave = sy.ethercat.Device(
            rack=1,
            name="EJ7342",
            input_pdos=[
                sy.ethercat.PDOEntry(
                    name="SubIndex 032",
                    pdo_name=f"DCM TxPDO-Map {i}",
                    index=0x1C32,
                    sub_index=0x20,
                    bit_length=1,
                    data_type="uint8",
                )
                for i in range(4)
            ],
        )
        entry = sy.ethercat.find_entry(slave, "SubIndex 032")
        assert (entry.index, entry.sub_index) == (0x1C32, 0x20)


@pytest.mark.ethercat
class TestEtherCATMasterResource:
    """Tests for the typed EtherCAT master resource."""

    KEY = UUID("11111111-1111-4111-8111-111111111111")
    MASTER: ClassVar[dict[str, object]] = {
        "rack": 1,
        "name": "EtherCAT eth0",
        "interface": "eth0",
    }

    def test_round_trips_the_network_name(self) -> None:
        """Should keep the network name that the user knows through JSON."""
        master = sy.ethercat.master.Master.model_validate(
            {**self.MASTER, "network_name": "Ethernet 2"}
        )
        parsed = sy.ethercat.master.Master.model_validate_json(master.model_dump_json())
        assert parsed.network_name == "Ethernet 2"

    def test_parses_a_master(self) -> None:
        """Should parse a master with an empty bus by default."""
        master = sy.ethercat.master.Master.model_validate(self.MASTER)
        assert master.interface == "eth0"
        assert master.slaves == []

    @pytest.mark.parametrize("missing", ["interface", "name"])
    def test_requires_a_field(self, missing: str) -> None:
        """Should reject a master without an interface or a name."""
        data = {k: v for k, v in self.MASTER.items() if k != missing}
        with pytest.raises(ValidationError):
            sy.ethercat.master.Master.model_validate(data)

    def test_resource_id(self) -> None:
        """Should name the master by its key under the ethercat_master type."""
        assert sy.ethercat.master.resource_id(self.KEY).type == "ethercat_master"
        assert sy.ethercat.master.resource_id(self.KEY).key == str(self.KEY)


ENTRY = {"name": "Value", "index": 0x6000, "sub_index": 1, "data_type": "int16"}


@pytest.mark.ethercat
class TestEtherCATSlaveResource:
    """Tests for the typed EtherCAT slave resource."""

    KEY = UUID("11111111-1111-4111-8111-111111111111")
    SLAVE: ClassVar[dict[str, object]] = {
        "rack": 1,
        "name": "EL3102",
        "vendor_id": 2,
        "product_code": 0x0C1E3052,
        "revision": 0x00110000,
        "master": "33333333-3333-4333-8333-333333333333",
    }

    def test_parses_an_unconfigured_slave(self) -> None:
        """Should parse a slave with no identifier, PDOs, or bindings by default."""
        slave = sy.ethercat.slave.Slave.model_validate(self.SLAVE)
        assert slave.serial == 0
        assert slave.identifier == ""
        assert not slave.disabled
        assert slave.pdos.inputs == []
        assert slave.read_bindings == []
        assert slave.op_modes == []
        assert slave.op_mode is None
        assert slave.switched_at is None

    def test_parses_the_switch_time(self) -> None:
        """Should parse the time of the last switch to Synnax only."""
        slave = sy.ethercat.slave.Slave.model_validate({**self.SLAVE, "switched_at": 5})
        assert slave.switched_at == sy.TimeStamp(5)

    @pytest.mark.parametrize("cycle", [0, 2**32])
    def test_rejects_an_op_mode_cycle_the_esc_cannot_hold(self, cycle: int) -> None:
        """Should reject an op mode choice with a zero or a 33-bit SYNC0 cycle."""
        with pytest.raises(ValidationError):
            sy.ethercat.slave.Slave.model_validate(
                {
                    **self.SLAVE,
                    "op_mode": {
                        "index": 0,
                        "assign_activate": 0x300,
                        "sync0_cycle": cycle,
                    },
                }
            )

    @pytest.mark.parametrize("missing", ["master", "vendor_id", "revision", "name"])
    def test_requires_a_field(self, missing: str) -> None:
        """Should reject a slave without a master, vendor ID, revision, or name."""
        data = {k: v for k, v in self.SLAVE.items() if k != missing}
        with pytest.raises(ValidationError):
            sy.ethercat.slave.Slave.model_validate(data)

    def test_resource_id(self) -> None:
        """Should name the slave by its key under the ethercat_slave type."""
        assert sy.ethercat.slave.resource_id(self.KEY).type == "ethercat_slave"
        assert sy.ethercat.slave.resource_id(self.KEY).key == str(self.KEY)

    def test_keeps_a_wide_serial(self) -> None:
        """Should keep a serial wider than 32 bits."""
        data = {**self.SLAVE, "serial": 2**40 + 1}
        assert sy.ethercat.slave.Slave.model_validate(data).serial == 2**40 + 1

    def test_parses_a_startup_parameter_by_data_type(self) -> None:
        """Should parse the variant that the data type names and keep a 64-bit value."""
        slave = sy.ethercat.slave.Slave.model_validate(
            {
                **self.SLAVE,
                "startup_parameters": [
                    {
                        "index": 0x8000,
                        "sub_index": 1,
                        "data_type": "uint64",
                        "value": 2**63 + 1,
                    }
                ],
            }
        )
        param = slave.startup_parameters[0]
        assert isinstance(param, sy.ethercat.slave.Uint64StartupParameter)
        assert param.value == 2**63 + 1

    @pytest.mark.parametrize(
        "change",
        [
            {"serial": 2**53},
            {"serial": -1},
            {"pdos": {"inputs": [{**ENTRY, "pdo_index": 0x1A00, "bit_length": 0}]}},
            {"pdos": {"inputs": [{**ENTRY, "pdo_index": 0x1600, "bit_length": 16}]}},
            {"pdos": {"outputs": [{**ENTRY, "pdo_index": 0x1A00, "bit_length": 1}]}},
            {
                "startup_parameters": [
                    {"index": 1, "sub_index": 0, "data_type": "uint8", "value": 256}
                ]
            },
            {
                "startup_parameters": [
                    {"index": 1, "sub_index": 0, "data_type": "bool", "value": 1}
                ]
            },
            {"read_bindings": [{"index": 0x6000, "sub_index": 1, "channel": 0}]},
            {"write_bindings": [{"index": 0x7000, "sub_index": 1, "command": 0}]},
        ],
    )
    def test_rejects_an_invalid_slave(self, change: dict[str, object]) -> None:
        """Should reject a serial above 2^53 - 1 or below 0, an entry with no bits or
        in the wrong PDO range, a bad startup value or type, and a zero binding
        channel."""
        with pytest.raises(ValidationError):
            sy.ethercat.slave.Slave.model_validate({**self.SLAVE, **change})
