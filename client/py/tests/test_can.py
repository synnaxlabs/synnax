#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import threading
from collections.abc import Iterator

import pytest
from pydantic import JsonValue

import synnax as sy
from tests.driver import Driver, read_command, set_reply
from tests.task_targets import TaskTargets
from x import payload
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
    requested: bool = False,
) -> sy.can.ReadTask:
    """Returns a read task on bus that reads one message into a new channel, and sends
    that message as a request when requested is true."""
    ic, message, level = _create_message(
        client, identifier if identifier is not None else sy.icd.CANIdentifier(id=0x123)
    )
    requests: list[sy.bus.Request] = []
    if requested:
        value = sy.icd.UnsignedWriteValue(value=payload.Unsigned(1))
        requests.append(
            sy.bus.Request(
                message=sy.icd.WriteMessage(
                    message=message.key,
                    bindings=[sy.icd.ValueWriteBinding(field=level.key, value=value)],
                ),
                rate=sy.Rate(5),
            )
        )
    task = sy.can.ReadTask(
        name=f"Read {random_name()}",
        entries=[
            sy.bus.ReadEntry(
                icd=ic.key,
                messages=[
                    sy.icd.ReadMessage(
                        message=message.key,
                        bindings=[sy.icd.ReadBinding(field=level.key, channel=1234)],
                    )
                ],
                requests=requests,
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
        name=f"Write {random_name()}",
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

    def test_configure_and_retrieve_read_task_with_requests(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store a read config whose entry sends an ICD message as a request."""
        bus = _create_bus(client, task_targets.rack)
        task = _read_task(client, task_targets, bus, requested=True)
        client.tasks.configure(task)
        parsed = sy.can.ReadTask(client.tasks.retrieve(key=task.key))
        assert parsed.config.entries[0].requests[0].rate == sy.Rate(5)
        assert parsed.config.entries == task.config.entries

    def test_reject_requests_on_listen_only_bus(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should refuse a read entry that sends requests on a listen-only bus."""
        bus = _create_bus(client, task_targets.rack, listen_only=True)
        task = _read_task(client, task_targets, bus, requested=True)
        with pytest.raises(
            sy.ValidationError, match="a read task cannot send requests on it"
        ):
            client.tasks.configure(task)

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


@pytest.fixture
def scan_task(client: sy.Synnax, silent_rack: sy.Rack) -> Iterator[sy.Task]:
    """The CAN scan task of a rack, as its Driver creates it."""
    scan = client.tasks.create(
        sy.Task(
            name="CAN Scanner", type="can_scan", rack=silent_rack.key, internal=True
        )
    )
    yield scan
    client.tasks.delete(scan.key)


def _scan_driver(
    client: sy.Synnax,
    scan: sy.Task,
    variant: sy.status.Variant,
    message: str,
    description: str = "",
    data: dict[str, JsonValue] | None = None,
) -> Driver:
    """Answers the next command of the scan task with a status."""

    def answer(ready: threading.Event) -> None:
        cmd = read_command(client, ready)
        assert cmd.task == scan.key
        assert cmd.type == "list_interfaces"
        set_reply(client, cmd, variant, message, description, data)

    return Driver(answer)


@pytest.mark.can
class TestListInterfaces:
    """Tests for the listing of the CAN interfaces that a Driver finds."""

    def test_interfaces(
        self, client: sy.Synnax, silent_rack: sy.Rack, scan_task: sy.Task
    ) -> None:
        """Should list the interfaces that the Driver finds."""
        driver = _scan_driver(
            client,
            scan_task,
            sy.status.VARIANT_SUCCESS,
            "Listed CAN interfaces",
            data={
                "interfaces": [
                    {
                        "adapter": {"backend": "socketcan", "interface": "can0"},
                        "product": "PCAN-USB FD",
                        "serial": "0042",
                    },
                    {"adapter": {"backend": "socketcan", "interface": "vcan0"}},
                ],
                "failures": [],
            },
        )
        assert client.can.list_interfaces(silent_rack.key) == sy.can.Listing(
            interfaces=[
                sy.can.Interface(
                    adapter=sy.can.bus.SocketcanAdapter(interface="can0"),
                    product="PCAN-USB FD",
                    serial="0042",
                ),
                sy.can.Interface(
                    adapter=sy.can.bus.SocketcanAdapter(interface="vcan0")
                ),
            ],
            failures=[],
        )
        driver.join()

    def test_failures(
        self, client: sy.Synnax, silent_rack: sy.Rack, scan_task: sy.Task
    ) -> None:
        """Should give why a backend could not list its interfaces, with the interfaces
        of the others."""
        message = "Kvaser CANlib library is not installed."
        driver = _scan_driver(
            client,
            scan_task,
            sy.status.VARIANT_WARNING,
            "Failed to list all CAN interfaces",
            message,
            data={
                "interfaces": [
                    {
                        "adapter": {
                            "backend": "gs_usb",
                            "serial": "0042002F3033510D35323839",
                            "interface": 0,
                        }
                    }
                ],
                "failures": [{"backend": "kvaser", "message": message}],
            },
        )
        assert client.can.list_interfaces(silent_rack.key) == sy.can.Listing(
            interfaces=[
                sy.can.Interface(
                    adapter=sy.can.bus.GsUSBAdapter(
                        serial="0042002F3033510D35323839", interface=0
                    )
                )
            ],
            failures=[sy.can.ListFailure(backend="kvaser", message=message)],
        )
        driver.join()

    def test_no_interfaces(
        self, client: sy.Synnax, silent_rack: sy.Rack, scan_task: sy.Task
    ) -> None:
        """Should list no interfaces when the Driver finds none."""
        driver = _scan_driver(
            client,
            scan_task,
            sy.status.VARIANT_SUCCESS,
            "Listed CAN interfaces",
            data={"interfaces": [], "failures": []},
        )
        assert client.can.list_interfaces(silent_rack.key) == sy.can.Listing(
            interfaces=[], failures=[]
        )
        driver.join()

    def test_refused_command(
        self, client: sy.Synnax, silent_rack: sy.Rack, scan_task: sy.Task
    ) -> None:
        """Should raise the reason when the Driver does not take the command."""
        reason = "The task does not accept the 'list_interfaces' command."
        driver = _scan_driver(
            client,
            scan_task,
            sy.status.VARIANT_ERROR,
            "Failed to execute command",
            reason,
        )
        with pytest.raises(RuntimeError) as err:
            client.can.list_interfaces(silent_rack.key)
        assert str(err.value) == f"Failed to execute command: {reason}"
        driver.join()

    def test_timeout(
        self, client: sy.Synnax, silent_rack: sy.Rack, scan_task: sy.Task
    ) -> None:
        """Should raise when no Driver answers within the timeout."""
        with pytest.raises(TimeoutError, match="acknowledge list_interfaces command"):
            client.can.list_interfaces(silent_rack.key, timeout=0.1)

    def test_no_scan_task(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise when the rack has no CAN scan task."""
        with pytest.raises(sy.NotFoundError, match="can_scan"):
            client.can.list_interfaces(rack.key)
