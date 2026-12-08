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

import synnax as sy
from tests.bus import create_read_entry, create_server, create_write_target
from tests.task_targets import TaskTargets

type ReadTask = sy.udp.ReadTask | sy.tcp.ReadTask | sy.serial.ReadTask
type WriteTask = sy.udp.WriteTask | sy.tcp.WriteTask | sy.serial.WriteTask


def _transports(kind: str) -> list[object]:
    """Returns a parameter of the kind task of each byte transport, with the framing
    its ICD needs."""
    return [
        pytest.param(
            name,
            getattr(module, kind),
            framing,
            id=name,
            marks=getattr(pytest.mark, name),
        )
        for name, module, framing in [
            ("udp", sy.udp, None),
            ("tcp", sy.tcp, sy.icd.CobsFraming()),
            ("serial", sy.serial, sy.icd.CobsFraming()),
        ]
    ]


def _device(
    transport: str, client: sy.Synnax, task_targets: TaskTargets
) -> dict[str, Any]:
    """Returns the device argument of a task of the transport. A serial task names a
    serial port by its UUID key, which task_targets points at a new port. A TCP task
    names a TCP server, which must exist. The other transports name a legacy device,
    which task_targets creates."""
    if transport == "serial":
        return {"device": uuid4()}
    if transport == "tcp":
        return {"device": create_server(client, task_targets.rack)}
    return {"device": "some-device"}


@pytest.mark.parametrize(("transport", "task_type", "framing"), _transports("ReadTask"))
class TestReadTask:
    """Tests for the read task configuration of each byte transport."""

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
            name="Read",
            **_device(transport, client, task_targets),
            data_saving_disabled=True,
            entries=[create_read_entry(client, framing)],
        )
        task_targets.attach(task.config)
        client.tasks.configure(task)
        parsed = task_type(client.tasks.retrieve(key=task.key))
        assert parsed.config.device == task.config.device
        assert parsed.config.data_saving_disabled is True
        assert parsed.config.entries[0].poll == sy.bus.Poll(
            query=b"\x01", rate=sy.Rate(5)
        )
        assert parsed.config.entries == task.config.entries


@pytest.mark.parametrize(
    ("transport", "task_type", "framing"), _transports("WriteTask")
)
class TestWriteTask:
    """Tests for the write task configuration of each byte transport."""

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
            name="Write",
            **_device(transport, client, task_targets),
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
