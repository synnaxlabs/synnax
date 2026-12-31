#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from typing import Any
from uuid import uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from tests.bus import create_read_entry, create_write_target
from tests.task_targets import TaskTargets
from x.strings import random_name
from x.testutil import untyped

type ReadTask = sy.tcp.ReadTask | sy.serial.ReadTask | sy.websocket.ReadTask
type WriteTask = sy.tcp.WriteTask | sy.serial.WriteTask | sy.websocket.WriteTask
type ServerTask = (
    sy.tcp.ReadTask | sy.tcp.WriteTask | sy.websocket.ReadTask | sy.websocket.WriteTask
)


def _transports(kind: str) -> list[object]:
    """Returns a parameter of the kind task of each transport, with the framing its ICD
    needs. A WebSocket message is a datagram, so its ICD needs none."""
    return [
        pytest.param(
            name,
            getattr(module, kind),
            framing,
            id=name,
            marks=getattr(pytest.mark, name),
        )
        for name, module, framing in [
            ("tcp", sy.tcp, sy.icd.CobsFraming()),
            ("serial", sy.serial, sy.icd.CobsFraming()),
            ("websocket", sy.websocket, None),
        ]
    ]


def _device(transport: str, task_targets: TaskTargets) -> dict[str, Any]:
    """Returns the device argument of a task of the transport. A serial task names a
    serial port by its UUID key, which task_targets points at a new port. A TCP or
    WebSocket task names a server of its own type, which must exist."""
    if transport == "serial":
        return {"device": uuid4()}
    if transport == "websocket":
        return {"device": task_targets.websocket_server()}
    return {"device": task_targets.tcp_server()}


@pytest.mark.parametrize(("transport", "task_type", "framing"), _transports("ReadTask"))
class TestReadTask:
    """Tests for the read task configuration of each transport."""

    def test_payload_type(
        self,
        transport: str,
        task_type: type[ReadTask],
        framing: sy.icd.Framing | None,
    ) -> None:
        """Should create a task of the read type of the transport."""
        task = task_type(name="Pump read")
        pld = task.to_payload()
        assert pld.type == f"{transport}_read"
        assert pld.name == "Pump read"

    def test_configure_and_retrieve_read_task(
        self,
        transport: str,
        task_type: type[ReadTask],
        framing: sy.icd.Framing | None,
        client: sy.Synnax,
        task_targets: TaskTargets,
    ) -> None:
        """Should store a read config that the task class parses again."""
        task = task_type(
            name=f"Read {uuid4()}",
            **_device(transport, task_targets),
            data_saving_disabled=True,
            entries=[create_read_entry(client, framing)],
        )
        task_targets.attach(task.config)
        client.tasks.configure(task)
        parsed = task_type(client.tasks.retrieve(key=task.key))
        assert parsed.config.device == task.config.device
        assert parsed.config.data_saving_disabled is True
        assert parsed.config.entries[0].requests[0].rate == sy.Rate(5)
        assert parsed.config.entries == task.config.entries


@pytest.mark.parametrize(
    ("transport", "task_type", "framing"), _transports("WriteTask")
)
class TestWriteTask:
    """Tests for the write task configuration of each transport."""

    def test_payload_type(
        self,
        transport: str,
        task_type: type[WriteTask],
        framing: sy.icd.Framing | None,
    ) -> None:
        """Should create a task of the write type of the transport."""
        task = task_type(name="Write")
        assert task.to_payload().type == f"{transport}_write"

    def test_configure_and_retrieve_write_task(
        self,
        transport: str,
        task_type: type[WriteTask],
        framing: sy.icd.Framing | None,
        client: sy.Synnax,
        task_targets: TaskTargets,
    ) -> None:
        """Should store a write config with a disabled target that binds no channels,
        which the task class parses again."""
        target = create_write_target(client, framing)
        task = task_type(
            name=f"Write {uuid4()}",
            **_device(transport, task_targets),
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
        parsed = task_type(client.tasks.retrieve(key=task.key))
        assert parsed.config.device == task.config.device
        assert parsed.config.targets[0].period == 100 * sy.TimeSpan.MILLISECOND
        assert parsed.config.targets == task.config.targets


@pytest.mark.parametrize(
    ("transport", "task_type"),
    [
        pytest.param(
            name, task_type, id=task_type.TYPE, marks=getattr(pytest.mark, name)
        )
        for name, module in [("tcp", sy.tcp), ("websocket", sy.websocket)]
        for task_type in (module.ReadTask, module.WriteTask)
    ],
)
class TestServerTask:
    """Tests for the server that a read or write task of a TCP or WebSocket transport
    names."""

    def test_no_server_by_default(
        self, transport: str, task_type: type[ServerTask]
    ) -> None:
        """Should name no server when the task gets none."""
        assert task_type(name="Pump").config.device is None

    def test_server_in_payload(
        self, transport: str, task_type: type[ServerTask]
    ) -> None:
        """Should put the key of the server in the config of the task payload."""
        key = uuid4()
        task = task_type(name="Pump", device=key)
        assert task.config.device == key
        assert task.to_payload().config["device"] == str(key)

    def test_reject_device_key(
        self, transport: str, task_type: type[ServerTask]
    ) -> None:
        """Should refuse the key of a legacy device in place of a server key."""
        with pytest.raises(ValidationError):
            untyped(task_type)(name="Pump", device="legacy-device")

    def test_configure_on_server(
        self,
        transport: str,
        task_type: type[ServerTask],
        client: sy.Synnax,
        task_targets: TaskTargets,
    ) -> None:
        """Should configure a task on a server and put it on the rack of the
        server."""
        server = _device(transport, task_targets)["device"]
        task = client.tasks.configure(task_type(name=random_name(), device=server))
        stored = client.tasks.retrieve(key=task.key)
        assert stored.rack == task_targets.rack
        assert task_type(stored).config.device == server

    def test_attach_keeps_server(
        self,
        transport: str,
        task_type: type[ServerTask],
        client: sy.Synnax,
        task_targets: TaskTargets,
    ) -> None:
        """Should keep the server of a task when task_targets attaches its config."""
        server = _device(transport, task_targets)["device"]
        task = task_type(name=random_name(), device=server)
        task_targets.attach(task.config)
        assert task.config.device == server
        client.tasks.configure(task)
        assert task_type(client.tasks.retrieve(key=task.key)).config.device == server

    def test_reject_missing_server(
        self, transport: str, task_type: type[ServerTask], client: sy.Synnax
    ) -> None:
        """Should refuse to configure a task on a server that the Core does not
        hold."""
        with pytest.raises(
            sy.ValidationError,
            match=rf"config\.device: {transport}_server \S+ does not exist",
        ):
            client.tasks.configure(task_type(name=random_name(), device=uuid4()))
