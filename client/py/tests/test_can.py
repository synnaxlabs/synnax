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


def _create_bus(
    client: sy.Synnax, rack: sy.rack.Key, *, listen_only: bool = False
) -> sy.can.bus.Bus:
    """Creates a CAN bus on the interface can0."""
    return client.can.buses.create(
        sy.can.bus.Bus(
            name=random_name(),
            rack=rack,
            adapter=sy.can.bus.SocketcanAdapter(interface="can0"),
            listen_only=listen_only,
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
    bus: sy.can.bus.Bus,
    *,
    identifier: sy.icd.CANIdentifier | None = None,
) -> sy.can.ReadTask:
    """Returns a read task on bus that reads one message into a new channel."""
    ic, message, level = _create_message(
        client, identifier if identifier is not None else sy.icd.CANIdentifier(id=0x123)
    )
    task = sy.can.ReadTask(
        name="Read",
        entries=[
            sy.can.ReadEntry(
                icd=ic.key,
                messages=[
                    sy.icd.ReadMessage(
                        message=message.key,
                        bindings=[sy.icd.ReadBinding(field=level.key, channel=1234)],
                    )
                ],
            )
        ],
    )
    task_targets.attach(task.config)
    task.config.device = bus.key
    return task


def _write_task(
    client: sy.Synnax,
    task_targets: TaskTargets,
    bus: sy.can.bus.Bus,
    identifier: sy.icd.CANIdentifier | None,
) -> sy.can.WriteTask:
    """Returns a write task on bus that sends one message every 100ms from the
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
    task.config.device = bus.key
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
        bus = _create_bus(client, task_targets.rack)
        task = _read_task(
            client,
            task_targets,
            bus,
            identifier=sy.icd.CANIdentifier(
                id=0x18FF0000, extended=True, mask=0xFFFF0000
            ),
        )
        client.tasks.configure(task)
        parsed = sy.can.ReadTask(client.tasks.retrieve(key=task.key))
        assert parsed.config.device == bus.key
        assert parsed.config.entries == task.config.entries

    def test_configure_and_retrieve_requests(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store the requests of an entry, and send one request per second by
        default."""
        bus = _create_bus(client, task_targets.rack)
        task = _read_task(
            client, task_targets, bus, identifier=sy.icd.CANIdentifier(id=0x7E8)
        )
        task.config.entries[0].requests = [
            sy.can.FrameRequest(id=0x7DF, data=b"\x02\x01\x0c\0\0\0\0\0"),
            sy.can.FrameRequest(
                id=0x18DB33F1,
                extended=True,
                data=b"\x02\x01\x05\0\0\0\0\0",
                rate=5 * sy.Rate.HZ,
            ),
        ]
        client.tasks.configure(task)
        parsed = sy.can.ReadTask(client.tasks.retrieve(key=task.key))
        requests = parsed.config.entries[0].requests
        assert requests == task.config.entries[0].requests
        assert [r.rate for r in requests] == [1 * sy.Rate.HZ, 5 * sy.Rate.HZ]

    def test_reject_request_on_listen_only_bus(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should refuse a read task that sends requests on a listen-only bus."""
        bus = _create_bus(client, task_targets.rack, listen_only=True)
        task = _read_task(client, task_targets, bus)
        client.tasks.configure(task)
        task.config.entries[0].requests = [sy.can.FrameRequest(id=0x7DF, data=b"\x01")]
        with pytest.raises(sy.ValidationError, match="is listen-only"):
            client.tasks.configure(task)

    def test_configure_and_retrieve_write_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store a write config that the task class parses again."""
        bus = _create_bus(client, task_targets.rack)
        task = _write_task(client, task_targets, bus, sy.icd.CANIdentifier(id=0x321))
        client.tasks.configure(task)
        parsed = sy.can.WriteTask(client.tasks.retrieve(key=task.key))
        assert parsed.config.targets[0].period == 100 * sy.TimeSpan.MILLISECOND
        assert parsed.config.targets == task.config.targets

    def test_save_message_with_no_identifier(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should save a message with no CAN identifier and report on the task status
        that the task cannot start."""
        bus = _create_bus(client, task_targets.rack)
        task = _write_task(client, task_targets, bus, None)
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

    def test_reject_write_on_listen_only_bus(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should refuse a write task on a listen-only bus."""
        bus = _create_bus(client, task_targets.rack, listen_only=True)
        task = _write_task(client, task_targets, bus, sy.icd.CANIdentifier(id=0x321))
        with pytest.raises(sy.ValidationError, match="is listen-only"):
            client.tasks.configure(task)
