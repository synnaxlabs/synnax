#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pydantic
import pytest

import synnax as sy
from synnax import can
from tests.bus import new_bus


@pytest.mark.can
class TestBusClient:
    def test_defaults(self) -> None:
        """Should fill the bus defaults."""
        bus = can.bus.Bus(
            rack=1,
            name="Engine bus",
            adapter=can.bus.SocketcanAdapter(interface="can0"),
        )
        assert bus.bitrate == 500000
        assert bus.fd is None
        assert bus.listen_only is False

    def test_kvaser_adapter(self) -> None:
        """Should read and write a bus on a Kvaser adapter."""
        adapter = can.bus.KvaserAdapter(
            ean="73-30130-01424-4", serial=21728, interface=1
        )
        bus = can.bus.Bus(rack=1, name="Engine bus", adapter=adapter)
        assert can.bus.Bus.model_validate(bus.model_dump()).adapter == adapter

    def test_gs_usb_adapter(self) -> None:
        """Should read and write a bus on a gs_usb adapter."""
        adapter = can.bus.GsUSBAdapter(serial="0042002F3033510D35323839", interface=1)
        bus = can.bus.Bus(rack=1, name="Engine bus", adapter=adapter)
        assert can.bus.Bus.model_validate(bus.model_dump()).adapter == adapter

    @pytest.mark.parametrize(
        "change",
        [
            {"adapter": {"backend": "socketcan", "interface": ""}},
            {"adapter": {"backend": "pcan", "interface": "can0"}},
            {
                "adapter": {
                    "backend": "kvaser",
                    "ean": "7330130014244",
                    "serial": 21728,
                    "interface": 0,
                }
            },
            {"adapter": {"backend": "gs_usb", "serial": "", "interface": 0}},
            {"adapter": None},
            {"bitrate": 0},
        ],
    )
    def test_invalid(self, change: dict[str, object]) -> None:
        """Should reject an invalid bus."""
        valid = {
            "rack": 1,
            "name": "Engine bus",
            "adapter": {"backend": "socketcan", "interface": "can0"},
        }
        with pytest.raises(pydantic.ValidationError):
            can.bus.Bus.model_validate({**valid, **change})

    def test_status_details_defaults(self) -> None:
        """Should read status details with no health as a closed bus."""
        details = can.bus.StatusDetails.model_validate(
            {"rack": 1, "bus": "22222222-2222-4222-8222-222222222222"}
        )
        assert details.state == "closed"
        assert details.connected is False
        assert (details.tx_errors, details.rx_errors) == (None, None)
        assert details.bus_load is None
        assert (details.error_frames, details.dropped, details.overruns) == (0, 0, 0)

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        created = client.can.buses.create(new_bus(rack))
        name = f"Renamed {uuid4()}"
        client.can.buses.dispatch(
            created.key,
            [
                can.bus.set(can.bus.SetPayload(path=["name"], value=name)),
                can.bus.set(can.bus.SetPayload(path=["bitrate"], value=250000)),
                can.bus.set(
                    can.bus.SetPayload(path=["fd"], value={"data_bitrate": 5000000})
                ),
            ],
        )
        stored = client.can.buses.retrieve(created.key)
        assert stored.name == name
        assert stored.bitrate == 250000
        assert stored.fd == can.bus.FD(data_bitrate=5000000)
        assert stored.adapter == can.bus.SocketcanAdapter(interface="can0")
