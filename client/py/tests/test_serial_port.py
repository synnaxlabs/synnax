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
from synnax import serial
from tests.bus import new_port
from x.strings import random_name


@pytest.mark.serial
class TestPortClient:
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

    def test_channels(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the channels that deploys made."""
        suffix = random_name()
        index = client.channels.create(
            name=f"serial_time_{suffix}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        lat = client.channels.create(
            name=f"serial_lat_{suffix}",
            data_type=sy.DataType.FLOAT64,
            index=index.key,
        )
        cmd = client.channels.create(
            name=f"serial_cmd_{suffix}",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
        )
        port = new_port(rack)
        port.reads = {
            "entry#message": serial.port.ReadChannels(
                index=index.key, channels={"/lat": lat.key}
            )
        }
        port.writes = {"target#cmd": serial.port.WriteChannel(channel=cmd.key)}
        created = client.serial.ports.create(port)
        stored = client.serial.ports.retrieve(created.key)
        assert stored.reads == port.reads
        assert stored.writes == port.writes
