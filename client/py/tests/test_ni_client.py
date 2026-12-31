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
from synnax import ni
from x.strings import random_name


def _create_device(client: sy.Synnax, rack: sy.Rack) -> ni.device.Device:
    return client.ni.devices.create(
        ni.device.Device(
            rack=rack.key,
            name=f"NI 9205 {uuid4()}",
            resource_name=str(uuid4()),
            model="9205",
        )
    )


@pytest.mark.ni
class TestNIDeviceClient:
    def test_create_and_retrieve_by_key(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should create a device and retrieve it by key with its status."""
        dev = _create_device(client, rack)
        got = client.ni.devices.retrieve(dev.key, include_status=True)
        assert got.name == dev.name
        assert got.rack == rack.key
        assert got.status is not None
        assert got.status.details is not None
        assert got.status.details.device == dev.key

    def test_retrieve_by_filter(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should retrieve the devices that a filter field selects."""
        first = _create_device(client, rack)
        second = _create_device(client, rack)
        got = client.ni.devices.retrieve(rack=rack.key)
        assert {d.key for d in got} == {first.key, second.key}
        one = client.ni.devices.retrieve(resource_name=first.resource_name, one=True)
        assert one.key == first.key

    def test_retrieve_by_chassis(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should select the modules of a chassis with chassis, and the standalone
        devices with nested set to false."""
        chassis = _create_chassis(client, rack)
        module = client.ni.devices.create(
            ni.device.Device(
                rack=rack.key,
                name=f"NI 9205 {uuid4()}",
                resource_name=str(uuid4()),
                model="9205",
                chassis=chassis.key,
            )
        )
        standalone = _create_device(client, rack)
        in_chassis = client.ni.devices.retrieve(chassis=chassis.key)
        assert [d.key for d in in_chassis] == [module.key]
        nested = client.ni.devices.retrieve(rack=rack.key, nested=True)
        assert [d.key for d in nested] == [module.key]
        on_rack = client.ni.devices.retrieve(rack=rack.key, nested=False)
        assert [d.key for d in on_rack] == [standalone.key]

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        dev = _create_device(client, rack)
        name = f"Renamed {uuid4()}"
        client.ni.devices.dispatch(
            dev.key,
            [
                ni.device.set(ni.device.SetPayload(path=["name"], value=name)),
                ni.device.set(ni.device.SetPayload(path=["identifier"], value="tc")),
            ],
        )
        got = client.ni.devices.retrieve(dev.key)
        assert got.name == name
        assert got.identifier == "tc"
        assert got.resource_name == dev.resource_name

    def test_dispatch_none_on_failure(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply none of the actions when one fails."""
        dev = _create_device(client, rack)
        with pytest.raises(
            sy.ValidationError, match="Identifier must be 2 to 12 characters"
        ):
            client.ni.devices.dispatch(
                dev.key,
                [
                    ni.device.set(ni.device.SetPayload(path=["name"], value="R")),
                    ni.device.set(
                        ni.device.SetPayload(path=["identifier"], value="1dev")
                    ),
                ],
            )
        assert client.ni.devices.retrieve(dev.key).name == dev.name

    def test_dispatch_missing(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no device has."""
        with pytest.raises(sy.NotFoundError):
            client.ni.devices.dispatch(
                uuid4(), ni.device.set(ni.device.SetPayload(path=["name"], value="R"))
            )

    def test_rename(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should rename a device and keep its other fields."""
        dev = _create_device(client, rack)
        name = f"Renamed {uuid4()}"
        client.ni.devices.rename(dev.key, name)
        got = client.ni.devices.retrieve(dev.key)
        assert got.name == name
        assert got.resource_name == dev.resource_name

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should delete a device."""
        dev = _create_device(client, rack)
        client.ni.devices.delete(dev.key)
        with pytest.raises(sy.NotFoundError):
            client.ni.devices.retrieve(dev.key)

    def test_replace(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should move the hardware of a device into another and delete the first."""
        old, new = _create_device(client, rack), _create_device(client, rack)
        client.ni.devices.replace(old.key, new.key)
        got = client.ni.devices.retrieve(old.key)
        assert (got.name, got.resource_name) == (old.name, new.resource_name)
        with pytest.raises(sy.NotFoundError):
            client.ni.devices.retrieve(new.key)

    def test_replace_other_model(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should move the channel of a port that another model does not have."""

        def create(model: str, ports: int) -> ni.device.Device:
            return client.ni.devices.create(
                ni.device.Device(
                    rack=rack.key,
                    name=random_name(),
                    resource_name=str(uuid4()),
                    model=model,
                    hardware=ni.device.Hardware(
                        analog_inputs=[
                            ni.device.AnalogInputPort(port=port)
                            for port in range(ports)
                        ]
                    ),
                )
            )

        old, new = create("PXIe-6363", 32), create("PXIe-6341", 16)
        ch = client.channels.create(
            name=random_name(), data_type=sy.DataType.FLOAT32, virtual=True
        )
        task = client.tasks.create(
            name=random_name(),
            type="ni_analog_read",
            rack=rack.key,
            config={
                "channels": [
                    {
                        "key": "0",
                        "type": "ai_voltage",
                        "device": str(old.key),
                        "port": 20,
                        "channel": ch.key,
                    }
                ]
            },
        )
        [unfit] = client.ni.devices.replace(old.key, new.key, dry_run=True).unfit
        assert (unfit.address, unfit.no_address) == ("ai20", False)
        client.ni.devices.replace(old.key, new.key, ports={ch.name: 3})
        config: Any = client.tasks.retrieve(task.key).config
        assert config["channels"][0]["port"] == 3
        assert client.ni.devices.retrieve(old.key).model == "PXIe-6341"

    def test_dispatch_identity(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should set an identity field and keep the name."""
        dev = _create_device(client, rack)
        serial = str(uuid4())
        client.ni.devices.dispatch(
            dev.key, ni.device.set(ni.device.SetPayload(path=["serial"], value=serial))
        )
        got = client.ni.devices.retrieve(dev.key)
        assert got.serial == serial
        assert got.name == dev.name

    def test_retrieve_one_by_name(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should return one device for a plain name, and refuse two matches."""
        name = f"NI {uuid4()}"
        devs = client.ni.devices.create(
            [
                ni.device.Device(
                    rack=rack.key,
                    name=name,
                    resource_name=str(uuid4()),
                    model="9205",
                    project=client.projects.create(name=f"Stand 3 {uuid4()}").key,
                )
                for _ in range(2)
            ]
        )
        assert len(devs) == 2
        with pytest.raises(sy.MultipleFoundError):
            client.ni.devices.retrieve(name=name)
        client.ni.devices.delete([devs[1].key])
        assert client.ni.devices.retrieve(name=name).key == devs[0].key


def _create_chassis(client: sy.Synnax, rack: sy.Rack) -> ni.chassis.Chassis:
    return client.ni.chassis.create(
        ni.chassis.Chassis(
            rack=rack.key,
            name=f"NI cDAQ-9189 {uuid4()}",
            resource_name=str(uuid4()),
            model="cDAQ-9189",
        )
    )


@pytest.mark.ni
class TestNIChassisClient:
    def test_retrieve_by_key_with_status(
        self, client: sy.Synnax, rack: sy.Rack
    ) -> None:
        """Should retrieve a chassis by key with its status."""
        chassis = _create_chassis(client, rack)
        got = client.ni.chassis.retrieve(chassis.key, include_status=True)
        assert got.name == chassis.name
        assert got.status is not None
        assert got.status.details is not None
        assert got.status.details.chassis == chassis.key

    def test_retrieve_by_filter(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should retrieve the chassis that a filter field selects."""
        chassis = _create_chassis(client, rack)
        assert [c.key for c in client.ni.chassis.retrieve(rack=rack.key)] == [
            chassis.key
        ]
        one = client.ni.chassis.retrieve(resource_name=chassis.resource_name, one=True)
        assert one.key == chassis.key

    def test_retrieve_one_by_name(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should return one chassis for a plain name."""
        chassis = _create_chassis(client, rack)
        name = f"NI {uuid4()}"
        client.ni.chassis.dispatch(
            chassis.key,
            ni.chassis.set(ni.chassis.SetPayload(path=["name"], value=name)),
        )
        assert client.ni.chassis.retrieve(name=name).key == chassis.key

    def test_dispatch_identity(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should set an identity field and keep the name."""
        chassis = _create_chassis(client, rack)
        client.ni.chassis.dispatch(
            chassis.key,
            ni.chassis.set(ni.chassis.SetPayload(path=["serial"], value="01A")),
        )
        got = client.ni.chassis.retrieve(chassis.key)
        assert got.serial == "01A"
        assert got.name == chassis.name

    def test_dispatch(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply the actions and keep the other fields."""
        chassis = _create_chassis(client, rack)
        name = f"Renamed {uuid4()}"
        client.ni.chassis.dispatch(
            chassis.key,
            [
                ni.chassis.set(ni.chassis.SetPayload(path=["name"], value=name)),
                ni.chassis.set(ni.chassis.SetPayload(path=["model"], value="Rev B")),
            ],
        )
        got = client.ni.chassis.retrieve(chassis.key)
        assert got.name == name
        assert got.model == "Rev B"
        assert got.resource_name == chassis.resource_name

    def test_dispatch_none_on_failure(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should apply none of the actions when one fails."""
        chassis = _create_chassis(client, rack)
        with pytest.raises(sy.ValidationError, match="name: required"):
            client.ni.chassis.dispatch(
                chassis.key,
                [
                    ni.chassis.set(ni.chassis.SetPayload(path=["model"], value="B")),
                    ni.chassis.set(ni.chassis.SetPayload(path=["name"], value="")),
                ],
            )
        assert client.ni.chassis.retrieve(chassis.key).model == "cDAQ-9189"

    def test_dispatch_missing(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a key no chassis has."""
        with pytest.raises(sy.NotFoundError):
            client.ni.chassis.dispatch(
                uuid4(),
                ni.chassis.set(ni.chassis.SetPayload(path=["name"], value="R")),
            )

    def test_rename(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should rename a chassis and keep its other fields."""
        chassis = _create_chassis(client, rack)
        name = f"Renamed {uuid4()}"
        client.ni.chassis.rename(chassis.key, name)
        got = client.ni.chassis.retrieve(chassis.key)
        assert got.name == name
        assert got.resource_name == chassis.resource_name

    def test_delete(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should delete a chassis."""
        chassis = _create_chassis(client, rack)
        client.ni.chassis.delete([chassis.key])
        with pytest.raises(sy.NotFoundError):
            client.ni.chassis.retrieve(chassis.key)
