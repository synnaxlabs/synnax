#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import random
from uuid import uuid4

import pytest

import synnax as sy
from synnax import labjack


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
        """Should refuse a device of another model and keep both devices."""
        old, t4 = new_device(rack), new_device(rack)
        t4.model = labjack.device.MODEL_T4
        old, t4 = client.labjack.devices.create([old, t4])
        with pytest.raises(sy.ValidationError, match="is a T4, but"):
            client.labjack.devices.replace(old.key, t4.key)
        assert client.labjack.devices.retrieve(t4.key).serial == t4.serial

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
