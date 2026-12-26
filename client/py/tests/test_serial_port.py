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
from tests.bus import new_port


@pytest.mark.serial
class TestPortClient:
    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        created = client.serial.ports.create(new_port(rack))
        name = f"Renamed {uuid4()}"
        client.serial.ports.dispatch(
            created.key,
            [
                serial.port.set(serial.port.SetPayload(path=["name"], value=name)),
                serial.port.set(
                    serial.port.SetPayload(path=["line", "baud_rate"], value=115200)
                ),
            ],
        )
        stored = client.serial.ports.retrieve(created.key)
        assert stored.name == name
        assert stored.line.baud_rate == 115200
        assert stored.path == "/dev/ttyUSB0"
