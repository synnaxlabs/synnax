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

import synnax as sy
from synnax import serial


def new_port(rack: sy.Rack, name: str = "Scale") -> serial.port.Port:
    return serial.port.Port(
        rack=rack.key,
        name=name,
        path="/dev/ttyUSB0",
        line=serial.port.Line(baud_rate=9600),
    )


@pytest.mark.serial
class TestPortClient:
    def test_create_and_retrieve(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should store a port and retrieve it by key."""
        created = client.serial.ports.create(new_port(rack))
        assert client.serial.ports.retrieve(created.key) == created

    def test_create_many(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should create several ports in one call."""
        ports = client.serial.ports.create([new_port(rack, "A"), new_port(rack, "B")])
        assert [s.name for s in ports] == ["A", "B"]

    def test_retrieve_by_rack(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the ports on a rack."""
        created = client.serial.ports.create(new_port(rack))
        ports = client.serial.ports.retrieve(rack=rack.key)
        assert [s.key for s in ports] == [created.key]

    def test_retrieve_status(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should fill the status of a port on request."""
        created = client.serial.ports.create(new_port(rack))
        retrieved = client.serial.ports.retrieve(created.key, include_status=True)
        assert retrieved.status is not None
        assert retrieved.status.details is not None
        assert retrieved.status.details.port == created.key

    def test_retrieve_missing(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no port has."""
        with pytest.raises(sy.NotFoundError):
            client.serial.ports.retrieve(uuid4())

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        created = client.serial.ports.create(new_port(rack))
        client.serial.ports.dispatch(
            created.key,
            [
                serial.port.set(serial.port.SetPayload(path=["name"], value="R")),
                serial.port.set(
                    serial.port.SetPayload(path=["line", "baud_rate"], value=115200)
                ),
            ],
        )
        stored = client.serial.ports.retrieve(created.key)
        assert stored.name == "R"
        assert stored.line.baud_rate == 115200
        assert stored.path == "/dev/ttyUSB0"

    def test_dispatch_missing(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no port has."""
        with pytest.raises(sy.NotFoundError):
            client.serial.ports.dispatch(
                uuid4(),
                serial.port.set(serial.port.SetPayload(path=["name"], value="R")),
            )

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should delete a port."""
        created = client.serial.ports.create(new_port(rack))
        client.serial.ports.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.serial.ports.retrieve(created.key)
