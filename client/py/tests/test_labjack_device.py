#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import random
from typing import Any
from uuid import uuid4

import pytest

import synnax as sy
from synnax import labjack
from x.strings import random_name


def new_device(rack: sy.Rack, name: str | None = None) -> labjack.device.Device:
    return labjack.device.Device(
        rack=rack.key,
        name=name or f"T7 {uuid4()}",
        serial=random.randint(1, 2**32 - 1),
        connection=labjack.device.CONNECTION_USB,
        model=labjack.device.MODEL_T7,
    )


@pytest.mark.labjack
class TestDeviceClient:
    def test_retrieve_by_serial(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the devices with a serial number."""
        created = client.labjack.devices.create(new_device(rack))
        devices = client.labjack.devices.retrieve(serial=created.serial)
        assert [d.key for d in devices] == [created.key]

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        created = client.labjack.devices.create(new_device(rack))
        name = f"Renamed {uuid4()}"
        client.labjack.devices.dispatch(
            created.key,
            [
                labjack.device.set(
                    labjack.device.SetPayload(path=["name"], value=name)
                ),
                labjack.device.set(
                    labjack.device.SetPayload(path=["identifier"], value="lj")
                ),
            ],
        )
        stored = client.labjack.devices.retrieve(created.key)
        assert stored.name == name
        assert stored.identifier == "lj"
        assert stored.serial == created.serial

    def test_dispatch_other_model(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should refuse an action that changes the model."""
        created = client.labjack.devices.create(new_device(rack))
        with pytest.raises(
            sy.ValidationError, match="model: cannot change from t7 to t4"
        ):
            client.labjack.devices.dispatch(
                created.key,
                labjack.device.set(
                    labjack.device.SetPayload(path=["model"], value="t4")
                ),
            )

    def test_rename(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should rename a device and keep the other fields."""
        created = client.labjack.devices.create(new_device(rack))
        name = f"Renamed {uuid4()}"
        client.labjack.devices.rename(created.key, name)
        retrieved = client.labjack.devices.retrieve(created.key)
        assert retrieved.name == name
        assert retrieved.serial == created.serial

    def test_rename_empty(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should refuse an empty name and keep the stored name."""
        created = client.labjack.devices.create(new_device(rack))
        with pytest.raises(sy.ValidationError, match="name: required"):
            client.labjack.devices.rename(created.key, "")
        assert client.labjack.devices.retrieve(created.key).name == created.name

    def test_replace(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should move the hardware of a device into another and delete the first."""
        old, new = client.labjack.devices.create([new_device(rack), new_device(rack)])
        client.labjack.devices.replace(old.key, new.key)
        got = client.labjack.devices.retrieve(old.key)
        assert (got.name, got.serial) == (old.name, new.serial)
        with pytest.raises(sy.NotFoundError):
            client.labjack.devices.retrieve(new.key)

    def test_replace_other_model(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should move and switch off the channels that do not fit another model."""
        old, t4 = new_device(rack), new_device(rack)
        t4.model = labjack.device.MODEL_T4
        old, t4 = client.labjack.devices.create([old, t4])
        fits, moves, off = (
            client.channels.create(
                name=random_name(), data_type=sy.DataType.FLOAT32, virtual=True
            )
            for _ in range(3)
        )
        task = labjack.ReadTask(
            name=random_name(),
            device=old.key,
            sample_rate=10,
            stream_rate=10,
            channels=[
                labjack.AnalogReadChannel(port=port, channel=ch.key)
                for port, ch in (("AIN0", fits), ("AIN12", moves), ("AIN13", off))
            ],
        )
        client.tasks.configure(task)

        def ports() -> list[str]:
            config: Any = client.tasks.retrieve(task.key).config
            return [
                "off" if ch["disabled"] else ch["port"] for ch in config["channels"]
            ]

        plan = client.labjack.devices.replace(old.key, t4.key, dry_run=True)
        assert [(u.channels, u.address, u.reason) for u in plan.unfit] == [
            ([moves.key], "AIN12", "a T4 has no port AIN12"),
            ([off.key], "AIN13", "a T4 has no port AIN13"),
        ]
        assert [(a.channels, a.note) for a in plan.adjusted] == [
            ([fits.key], "coarser readings (12-bit)")
        ]
        with pytest.raises(sy.ValidationError, match="do not fit the replacement"):
            client.labjack.devices.replace(old.key, t4.key, ports={moves.key: 1})
        assert client.labjack.devices.retrieve(t4.key).serial == t4.serial
        assert ports() == ["AIN0", "AIN12", "AIN13"]

        res = client.labjack.devices.replace(
            old.key, t4.key, ports={moves.name: "AIN1", off.key: None}
        )
        assert res.moved[0].to.address == "AIN1"
        assert res.all_off == []
        assert ports() == ["AIN0", "AIN1", "off"]
        got = client.labjack.devices.retrieve(old.key)
        assert (got.model, got.serial) == ("t4", t4.serial)

    def test_retrieve_by_model(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should keep the devices of a model."""
        created = client.labjack.devices.create(new_device(rack))
        devices = client.labjack.devices.retrieve(
            rack=rack.key, model=labjack.device.MODEL_T7
        )
        assert [d.key for d in devices] == [created.key]
        assert (
            client.labjack.devices.retrieve(
                rack=rack.key, model=labjack.device.MODEL_T4
            )
            == []
        )

    def test_retrieve_order(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should page through devices by name without regard to case."""
        names = [f"{uuid4().hex}{n}" for n in ["b", "A", "c"]]
        client.labjack.devices.create([new_device(rack, n) for n in names])
        order = labjack.device.Order(field="name")
        pages: list[list[labjack.device.Device]] = []
        after: labjack.device.Cursor | None = None
        while page := client.labjack.devices.retrieve(
            name=names, order=order, after=after, limit=2
        ):
            pages.append(page)
            after = labjack.device.Cursor(key=page[-1].key, name=page[-1].name)
        assert [len(p) for p in pages] == [2, 1]
        assert [d.name for p in pages for d in p] == sorted(names, key=str.lower)
