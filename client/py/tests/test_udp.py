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
from tests.task_targets import TaskTargets
from x import payload
from x.strings import random_name


@pytest.mark.udp
class TestUDPReadTask:
    """Tests for UDP read task configuration."""

    def test_payload_type(self) -> None:
        """Should create a task of the UDP read type."""
        task = sy.udp.ReadTask(device="socket-1", name="Pump read")
        pld = task.to_payload()
        assert pld.type == "udp_read"
        assert pld.name == "Pump read"

    def test_configure_and_retrieve_read_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store a read config that the task class parses again."""
        level = sy.icd.UnsignedBinaryField(name="level", start_bit=0, bit_length=8)
        message = sy.icd.Message(
            name="Reading", payload=sy.icd.BinaryPayload(fields=[level])
        )
        ic = client.icds.create(name=random_name(), messages=[message])
        task = sy.udp.ReadTask(
            name="Read",
            device="some-socket",
            data_saving_disabled=True,
            entries=[
                sy.bus.ReadEntry(
                    icd=ic.key,
                    messages=[
                        sy.icd.ReadMessage(
                            message=message.key,
                            bindings=[
                                sy.icd.ReadBinding(field=level.key, channel=1234)
                            ],
                        )
                    ],
                    poll=sy.bus.Poll(query=b"\x01", rate=sy.Rate(5)),
                )
            ],
        )
        task_targets.attach(task.config)
        client.tasks.configure(task)
        parsed = sy.udp.ReadTask(client.tasks.retrieve(key=task.key))
        assert parsed.config.data_saving_disabled is True
        assert parsed.config.entries[0].poll == sy.bus.Poll(
            query=b"\x01", rate=sy.Rate(5)
        )
        assert parsed.config.entries == task.config.entries


@pytest.mark.udp
class TestUDPWriteTask:
    """Tests for UDP write task configuration."""

    def test_payload_type(self) -> None:
        """Should create a task of the UDP write type."""
        task = sy.udp.WriteTask(name="Write", device="socket-1")
        assert task.to_payload().type == "udp_write"

    def test_configure_and_retrieve_write_task(
        self, client: sy.Synnax, task_targets: TaskTargets
    ) -> None:
        """Should store a write config that the task class parses again."""
        valve = sy.icd.UnsignedBinaryField(name="valve", start_bit=0, bit_length=8)
        unit = sy.icd.UnsignedBinaryField(name="unit", start_bit=8, bit_length=8)
        message = sy.icd.Message(
            name="Command", payload=sy.icd.BinaryPayload(fields=[valve, unit])
        )
        ic = client.icds.create(name=random_name(), messages=[message])
        task = sy.udp.WriteTask(
            name="Write",
            device="some-socket",
            targets=[
                sy.bus.WriteTarget(
                    icd=ic.key,
                    message=sy.icd.WriteMessage(
                        message=message.key,
                        bindings=[
                            sy.icd.ChannelWriteBinding(field=valve.key, channel=4321),
                            sy.icd.ValueWriteBinding(
                                field=unit.key,
                                value=sy.icd.UnsignedWriteValue(
                                    value=payload.Unsigned(1)
                                ),
                            ),
                        ],
                    ),
                    period=100 * sy.TimeSpan.MILLISECOND,
                )
            ],
        )
        task_targets.attach(task.config)
        client.tasks.configure(task)
        parsed = sy.udp.WriteTask(client.tasks.retrieve(key=task.key))
        assert parsed.config.targets[0].period == 100 * sy.TimeSpan.MILLISECOND
        assert parsed.config.targets == task.config.targets


SOCKET = {
    "key": "22222222-2222-4222-8222-222222222222",
    "rack": 1,
    "name": "Telemetry downlink",
    "local": {"port": 5020},
    "remote": {"host": "10.0.0.5", "port": 6000},
}


@pytest.mark.udp
class TestUDPSocket:
    """Tests for the typed UDP socket schema."""

    def test_parse(self) -> None:
        """Should parse a socket and leave the local host absent."""
        socket = sy.udp.socket.Socket.model_validate(SOCKET)
        assert socket.local.host is None
        assert socket.local.port == 5020
        assert socket.remote is not None
        assert socket.remote.port == 6000

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"local": {"host": "", "port": 5020}},
            {"local": {"host": "localhost", "port": 5020}},
            {"local": {"port": 0}},
            {"remote": {"host": "", "port": 6000}},
            {"remote": {"host": "10.0.0.5"}},
        ],
    )
    def test_reject_invalid(self, change: dict[str, object]) -> None:
        """Should reject an invalid socket."""
        with pytest.raises(ValidationError):
            sy.udp.socket.Socket.model_validate({**SOCKET, **change})

    def test_set_action(self) -> None:
        """Should build a set action on the remote port of a socket."""
        action = sy.udp.socket.set(
            sy.udp.socket.SetPayload(path=["remote", "port"], value=7000)
        )
        assert action.type == "set"
        assert action.set.path == ["remote", "port"]

    def test_resource_id(self) -> None:
        """Should name the UDP socket type in its resource ID."""
        assert sy.udp.socket.resource_id(uuid4()).type == "udp_socket"
