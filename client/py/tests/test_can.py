#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest

import synnax as sy
from tests.task_targets import TaskTargets
from x.strings import random_name


def _create_device(
    client: sy.Synnax, rack: sy.rack.Key, *, listen_only: bool = False
) -> sy.Device:
    """Creates a CAN device on the interface can0."""
    props = sy.can.Properties(port="can0", listen_only=listen_only)
    return client.devices.create(
        sy.Device(
            key=random_name(),
            name=random_name(),
            rack=rack,
            location="can0",
            make="can",
            model="can",
            properties=props.model_dump(mode="json"),
        )
    )


def _create_message(
    client: sy.Synnax, identifier: sy.icd.CANIdentifier | None
) -> tuple[sy.ICD, sy.icd.Message, sy.icd.UnsignedBinaryField]:
    """Creates an ICD with one message of one byte field, with identifier."""
    level = sy.icd.UnsignedBinaryField(name="level", start_bit=0, bit_length=8)
    message = sy.icd.Message(
        name="Reading",
        payload=sy.icd.BinaryPayload(identifier=identifier, fields=[level]),
    )
    ic = client.icds.create(sy.ICD(name=random_name(), messages=[message]))
    return ic, message, level


def _read_task(
    client: sy.Synnax,
    task_targets: TaskTargets,
    device: sy.Device,
    *,
    identifier: sy.icd.CANIdentifier | None = None,
    poll: sy.bus.Poll | None = None,
) -> sy.can.ReadTask:
    """Returns a read task on device that reads one message into a new channel."""
    ic, message, level = _create_message(
        client, identifier if identifier is not None else sy.icd.CANIdentifier(id=0x123)
    )
    task = sy.can.ReadTask(
        name="Read",
        entries=[
            sy.bus.ReadEntry(
                icd=ic.key,
                messages=[
                    sy.icd.ReadMessage(
                        message=message.key,
                        bindings=[sy.icd.ReadBinding(field=level.key, channel=1234)],
                    )
                ],
                poll=poll,
            )
        ],
    )
    task_targets.attach(task.config)
    task.config.device = device.key
    return task


def _write_task(
    client: sy.Synnax,
    task_targets: TaskTargets,
    device: sy.Device,
    identifier: sy.icd.CANIdentifier | None,
) -> sy.can.WriteTask:
    """Returns a write task on device that sends one message every 100ms from the
    commands of a new channel."""
    ic, message, level = _create_message(client, identifier)
    task = sy.can.WriteTask(
        name="Write",
        targets=[
            sy.bus.WriteTarget(
                icd=ic.key,
                message=sy.icd.WriteMessage(
                    message=message.key,
                    bindings=[
                        sy.icd.ChannelWriteBinding(field=level.key, channel=4321)
                    ],
                ),
                period=100 * sy.TimeSpan.MILLISECOND,
            )
        ],
    )
    task_targets.attach(task.config)
    task.config.device = device.key
    return task


@pytest.mark.can
class TestCANTask:
    """Tests for the CAN read and write task configurations."""

    def test_payload_types(self) -> None:
        """Should create tasks of the CAN read and write types."""
        assert sy.can.ReadTask(name="Read").to_payload().type == "can_read"
        assert sy.can.WriteTask(name="Write").to_payload().type == "can_write"

    def test_configure_and_retrieve_read_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store a read config that the task class parses again."""
        dev = _create_device(client, task_targets.rack)
        task = _read_task(
            client,
            task_targets,
            dev,
            identifier=sy.icd.CANIdentifier(
                id=0x18FF0000, extended=True, mask=0xFFFF0000
            ),
        )
        client.tasks.configure(task)
        parsed = sy.can.ReadTask(client.tasks.retrieve(key=task.key))
        assert parsed.config.device == dev.key
        assert parsed.config.entries == task.config.entries

    def test_configure_and_retrieve_write_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store a write config that the task class parses again."""
        dev = _create_device(client, task_targets.rack)
        task = _write_task(client, task_targets, dev, sy.icd.CANIdentifier(id=0x321))
        client.tasks.configure(task)
        parsed = sy.can.WriteTask(client.tasks.retrieve(key=task.key))
        assert parsed.config.targets[0].period == 100 * sy.TimeSpan.MILLISECOND
        assert parsed.config.targets == task.config.targets

    def test_reject_poll(self, client: sy.Synnax, task_targets: TaskTargets) -> None:
        """Should refuse a read entry that polls, since a CAN device sends frames on
        its own."""
        dev = _create_device(client, task_targets.rack)
        task = _read_task(
            client,
            task_targets,
            dev,
            poll=sy.bus.Poll(query=b"\x01", rate=sy.Rate(5)),
        )
        with pytest.raises(sy.ValidationError, match="remove the poll"):
            client.tasks.configure(task)

    def test_save_message_with_no_identifier(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should save a message with no CAN identifier and report on the task status
        that the task cannot start."""
        dev = _create_device(client, task_targets.rack)
        task = _write_task(client, task_targets, dev, None)
        client.tasks.configure(task)
        ic = client.icds.retrieve(key=task.config.targets[0].icd)
        status = client.tasks.retrieve(key=task.key, include_status=True).status
        assert status is not None
        assert status.variant == sy.status.VARIANT_ERROR
        assert status.message == "Task cannot start"
        assert (
            f"Message Reading of ICD {ic.name} has no CAN identifier. Change the "
            "config, then deploy the task." in status.description
        )

    def test_reject_write_on_listen_only_device(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should refuse a write task on a listen-only device."""
        dev = _create_device(client, task_targets.rack, listen_only=True)
        task = _write_task(client, task_targets, dev, sy.icd.CANIdentifier(id=0x321))
        with pytest.raises(sy.ValidationError, match="is listen-only"):
            client.tasks.configure(task)
