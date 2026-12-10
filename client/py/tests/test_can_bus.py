#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pydantic
import pytest

import synnax as sy
from synnax import can
from tests.bus import new_bus
from x.strings import random_name


@pytest.mark.can
class TestBusClient:
    def test_defaults(self) -> None:
        """Should fill the bus defaults."""
        bus = can.bus.Bus(rack=1, name="Engine bus", interface="can0")
        assert bus.backend == "socketcan"
        assert bus.bitrate == 500000
        assert bus.fd is None
        assert bus.listen_only is False

    @pytest.mark.parametrize(
        "change",
        [{"interface": ""}, {"bitrate": 0}, {"backend": "pcan"}],
    )
    def test_invalid(self, change: dict[str, object]) -> None:
        """Should reject an invalid bus."""
        with pytest.raises(pydantic.ValidationError):
            can.bus.Bus.model_validate(
                {"rack": 1, "name": "Engine bus", "interface": "can0", **change}
            )

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        created = client.can.buses.create(new_bus(rack))
        client.can.buses.dispatch(
            created.key,
            [
                can.bus.set(can.bus.SetPayload(path=["name"], value="R")),
                can.bus.set(can.bus.SetPayload(path=["bitrate"], value=250000)),
                can.bus.set(
                    can.bus.SetPayload(path=["fd"], value={"data_bitrate": 5000000})
                ),
            ],
        )
        stored = client.can.buses.retrieve(created.key)
        assert stored.name == "R"
        assert stored.bitrate == 250000
        assert stored.fd == can.bus.FD(data_bitrate=5000000)
        assert stored.interface == "can0"

    def test_channels(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the channels that deploys made."""
        suffix = random_name()
        index = client.channels.create(
            name=f"can_time_{suffix}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        rpm = client.channels.create(
            name=f"can_rpm_{suffix}",
            data_type=sy.DataType.FLOAT64,
            index=index.key,
        )
        cmd = client.channels.create(
            name=f"can_cmd_{suffix}",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
        )
        bus = new_bus(rack)
        bus.reads = {
            "entry#message": can.bus.ReadChannels(
                index=index.key, channels={"/rpm": rpm.key}
            )
        }
        bus.writes = {"target#cmd": can.bus.WriteChannel(channel=cmd.key)}
        created = client.can.buses.create(bus)
        stored = client.can.buses.retrieve(created.key)
        assert stored.reads == bus.reads
        assert stored.writes == bus.writes
