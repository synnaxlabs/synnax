#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from tests.bus import create_read_entry, create_write_target
from tests.task_targets import TaskTargets


@pytest.mark.serial
class TestSerialReadTask:
    """Tests for serial read task configuration."""

    def test_payload_type(self) -> None:
        """Should create a task of the serial read type."""
        task = sy.serial.ReadTask(device="port-1", name="Pump read")
        pld = task.to_payload()
        assert pld.type == "serial_read"
        assert pld.name == "Pump read"

    def test_configure_and_retrieve_read_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store a read config that the task class parses again."""
        task = sy.serial.ReadTask(
            name="Read",
            device="some-port",
            data_saving_disabled=True,
            entries=[create_read_entry(client, sy.icd.CobsFraming())],
        )
        task_targets.attach(task.config)
        client.tasks.configure(task)
        parsed = sy.serial.ReadTask(client.tasks.retrieve(key=task.key))
        assert parsed.config.data_saving_disabled is True
        assert parsed.config.entries[0].poll == sy.bus.Poll(
            query=b"\x01", rate=sy.Rate(5)
        )
        assert parsed.config.entries == task.config.entries


@pytest.mark.serial
class TestSerialWriteTask:
    """Tests for serial write task configuration."""

    def test_payload_type(self) -> None:
        """Should create a task of the serial write type."""
        task = sy.serial.WriteTask(name="Write", device="port-1")
        assert task.to_payload().type == "serial_write"

    def test_configure_and_retrieve_write_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store a write config with a disabled target that binds no channels,
        which the task class parses again."""
        target = create_write_target(client, sy.icd.CobsFraming())
        task = sy.serial.WriteTask(
            name="Write",
            device="some-port",
            targets=[
                target,
                sy.bus.WriteTarget(
                    disabled=True,
                    icd=target.icd,
                    message=sy.icd.WriteMessage(message=target.message.message),
                ),
            ],
        )
        task_targets.attach(task.config)
        client.tasks.configure(task)
        parsed = sy.serial.WriteTask(client.tasks.retrieve(key=task.key))
        assert parsed.config.targets[0].period == 100 * sy.TimeSpan.MILLISECOND
        assert parsed.config.targets == task.config.targets


PORT = {
    "key": "22222222-2222-4222-8222-222222222222",
    "rack": 1,
    "name": "GPS receiver",
    "path": "/dev/ttyUSB0",
    "line": {},
}


@pytest.mark.serial
class TestSerialPort:
    """Tests for the typed serial port schema."""

    def test_parse(self) -> None:
        """Should parse a port and apply the line defaults."""
        port = sy.serial.port.Port.model_validate(PORT)
        assert port.line.baud_rate == 9600
        assert port.line.data_bits == 8
        assert port.line.parity == "none"
        assert port.line.stop_bits == "1"
        assert port.line.flow_control == "none"

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"path": ""},
            {"line": {"data_bits": 4}},
            {"line": {"parity": "third"}},
        ],
    )
    def test_reject_invalid(self, change: dict[str, object]) -> None:
        """Should reject an invalid port."""
        with pytest.raises(ValidationError):
            sy.serial.port.Port.model_validate({**PORT, **change})

    def test_properties_reuse_line(self) -> None:
        """Should parse the legacy properties with the line settings of a port."""
        props = sy.serial.Properties.model_validate({"port": "COM3", "parity": "even"})
        assert props.parity == "even"
        assert props.baud_rate == 9600

    def test_resource_id(self) -> None:
        """Should name the serial port type in its resource ID."""
        assert sy.serial.port.resource_id(uuid4()).type == "serial_port"
