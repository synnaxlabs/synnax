#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


import random
from collections.abc import Callable
from functools import partial
from typing import Protocol

import synnax as sy
from console.case import ConsoleCase
from framework.hardware_case import HardwareCase
from x import net


class _Stored(Protocol):
    """The stored status of a record."""

    @property
    def variant(self) -> str: ...

    @property
    def message(self) -> str: ...


_StatusOf = Callable[[], _Stored | None]


class DevicesToolbar(HardwareCase, ConsoleCase):
    """Test device toolbar operations in the Console UI.

    Covers the rc.md checklist for Console > Resources Toolbar > Devices:
    - Devices visible in toolbar
    - Device icons by integration
    - Device state display
    - Configure unconfigured device
    - Change identifier on configured device
    - Rename device and chassis
    - Delete device, and a chassis with the devices it holds
    """

    def setup(self) -> None:
        super().setup()
        self.suffix: int = random.randint(1000, 9999)
        # The rack runs no Driver, so no scan or health check changes the records.
        self.rack = self.create_test_rack(f"Devices rack {self.suffix}")

        self.chassis_a = self._create_chassis("cDAQ-9178 A", "cDAQ-9178", "cDAQ1")
        self.chassis_b = self._create_chassis("cDAQ-9174 B", "cDAQ-9174", "cDAQ2")
        self.mod_1, self.mod_2, self.mod_3, self.mod_b = self._create_ni_devices(
            [
                ("NI 9205", "NI 9205", "cDAQ1Mod1", self.chassis_a.key, None),
                ("NI 9263", "NI 9263", "cDAQ1Mod2", self.chassis_a.key, None),
                ("NI 9401", "NI 9401", "cDAQ1Mod3", self.chassis_a.key, None),
                ("NI 9219", "NI 9219", "cDAQ2Mod1", self.chassis_b.key, None),
            ]
        )
        self.modules = [self.mod_1, self.mod_2, self.mod_3]
        self.standalone, self.configured_dev, self.unconfigured_dev = (
            self._create_ni_devices(
                [
                    ("PXI-6255", "PXI-6255", "Dev1", None, None),
                    ("USB-6000", "USB-6000", "Dev2", None, "OriginalID"),
                    ("USB-6001", "USB-6001", "Dev3", None, None),
                ]
            )
        )

        self.opc_server = self.client.opcua.servers.create(
            sy.opcua.server.Server(
                name=self._suffixed("OPC Server"),
                rack=self.rack.key,
                connection=sy.opcua.server.Connection(
                    endpoint="opc.tcp://localhost:4840"
                ),
            )
        )
        address = net.Address(host="192.168.1.100", port=502)
        self.modbus_server = self.client.modbus.servers.create(
            sy.modbus.server.Server(
                name=self._suffixed("Modbus TCP"),
                rack=self.rack.key,
                connection=sy.modbus.server.TCPConnection(address=address),
            )
        )
        self.http_server = self.client.http.servers.create(
            sy.http.server.Server(
                name=self._suffixed("HTTP server"),
                rack=self.rack.key,
                address=net.Address(host="localhost", port=8080),
                transport=sy.tls.PlaintextTransport(),
            )
        )
        self.ethercat_master = self.client.ethercat.masters.create(
            sy.ethercat.master.Master(
                name=self._suffixed("EtherCAT master"),
                rack=self.rack.key,
                interface="eth0",
            )
        )

    def _suffixed(self, name: str) -> str:
        return f"{name} ({self.suffix})"

    def _create_chassis(
        self, name: str, model: str, resource_name: str
    ) -> sy.ni.chassis.Chassis:
        return self.client.ni.chassis.create(
            sy.ni.chassis.Chassis(
                rack=self.rack.key,
                name=self._suffixed(name),
                model=model,
                resource_name=f"{resource_name}-{self.suffix}",
            )
        )

    def _create_ni_devices(
        self,
        specs: list[tuple[str, str, str, sy.ni.chassis.Key | None, str | None]],
    ) -> list[sy.ni.device.Device]:
        """Create NI devices from (name, model, resource name, chassis, identifier)."""
        return self.client.ni.devices.create(
            [
                sy.ni.device.Device(
                    rack=self.rack.key,
                    name=self._suffixed(name),
                    model=model,
                    resource_name=f"{resource_name}-{self.suffix}",
                    alias=resource_name,
                    chassis=chassis,
                    identifier=identifier,
                )
                for name, model, resource_name, chassis, identifier in specs
            ]
        )

    def run(self) -> None:
        self.test_devices_visible()
        self.test_device_icons()
        self.test_configure_device()
        self.test_device_state_display()
        self.test_change_identifier()
        self.test_rename_single_device()
        self.test_rename_chassis()
        self.test_delete_single_device()
        self.test_delete_chassis_with_devices()

    def test_devices_visible(self) -> None:
        """All created devices should appear in the devices toolbar."""
        self.log("Testing: Devices visible in toolbar")
        for name in [
            self.chassis_a.name,
            *(mod.name for mod in self.modules),
            self.standalone.name,
            self.configured_dev.name,
            self.chassis_b.name,
        ]:
            assert self.console.devices.exists(name), (
                f"Device '{name}' should be visible in the devices toolbar"
            )

    def test_device_icons(self) -> None:
        """Each device should display the icon of its integration."""
        self.log("Testing: Device icons")
        cases = [
            (self.chassis_a.name, "ni"),
            (self.standalone.name, "ni"),
            (self.configured_dev.name, "ni"),
            (self.chassis_b.name, "ni"),
            (self.unconfigured_dev.name, "ni"),
            (self.opc_server.name, "opcua"),
            (self.modbus_server.name, "modbus"),
            (self.http_server.name, "http"),
            (self.ethercat_master.name, "ethercat"),
        ]
        for name, expected in cases:
            icon = self.console.devices.get_icon(name)
            assert icon == expected, (
                f"Device '{name}' should have '{expected}' icon, got '{icon}'"
            )

    def test_configure_device(self) -> None:
        """Configure an unconfigured device, then change its identifier."""
        self.log("Testing: Configure device flow")
        dev = self.unconfigured_dev
        self.console.devices.configure(
            dev.name, device_name="NI USB-6001", identifier="lt"
        )

        retrieved = self.client.ni.devices.retrieve(dev.key)
        assert retrieved.name == "NI USB-6001", (
            f"Expected name 'NI USB-6001', got '{retrieved.name}'"
        )
        assert retrieved.identifier == "lt", (
            f"Expected identifier 'lt', got '{retrieved.identifier}'"
        )

        self.console.devices.change_identifier("NI USB-6001", "lt_new")
        retrieved = self.client.ni.devices.retrieve(dev.key)
        assert retrieved.identifier == "lt_new", (
            f"Expected identifier 'lt_new', got '{retrieved.identifier}'"
        )
        self.unconfigured_dev = retrieved

    def test_device_state_display(self) -> None:
        """Each device shows the variant and the message of its stored status."""
        self.log("Testing: Device state display")
        c = self.client
        cases: list[tuple[str, _StatusOf]] = [
            *(
                (ch.name, partial(_status, c.ni.chassis.retrieve, ch.key))
                for ch in [self.chassis_a, self.chassis_b]
            ),
            *(
                (dev.name, partial(_status, c.ni.devices.retrieve, dev.key))
                for dev in [
                    *self.modules,
                    self.standalone,
                    self.configured_dev,
                    self.unconfigured_dev,
                ]
            ),
            (
                self.opc_server.name,
                partial(_status, c.opcua.servers.retrieve, self.opc_server.key),
            ),
            (
                self.modbus_server.name,
                partial(_status, c.modbus.servers.retrieve, self.modbus_server.key),
            ),
            (
                self.http_server.name,
                partial(_status, c.http.servers.retrieve, self.http_server.key),
            ),
            (
                self.ethercat_master.name,
                partial(_status, c.ethercat.masters.retrieve, self.ethercat_master.key),
            ),
        ]
        for name, stored in cases:
            # A Driver can change the status between the two reads.
            check = partial(self._shows_stored_status, name, stored)
            if sy.poll(check, timeout=10) is None:
                raise AssertionError(f"'{name}' should show its stored status")

    def _shows_stored_status(self, name: str, stored: _StatusOf) -> bool | None:
        status = stored()
        shown = self.console.devices.get_status(name)
        if status is None:
            return None
        matched = (shown.variant, shown.message) == (status.variant, status.message)
        return True if matched else None

    def test_change_identifier(self) -> None:
        """Change identifier should update the device's identifier."""
        self.log("Testing: Change identifier on configured device")
        new_id = f"NewID_{self.suffix}"
        self.console.devices.change_identifier(self.configured_dev.name, new_id)
        updated = self.client.ni.devices.retrieve(self.configured_dev.key)
        assert updated.identifier == new_id, (
            f"Expected identifier '{new_id}', got '{updated.identifier}'"
        )

    def test_rename_single_device(self) -> None:
        """Rename a standalone device via context menu."""
        self.log("Testing: Rename single device")
        new_name = self._suffixed("Renamed PXI")
        self.console.devices.rename(old_name=self.standalone.name, new_name=new_name)
        updated = self.client.ni.devices.retrieve(self.standalone.key)
        assert updated.name == new_name, (
            f"Expected name '{new_name}', got '{updated.name}'"
        )
        self.standalone = updated

    def test_rename_chassis(self) -> None:
        """Rename a chassis via context menu."""
        self.log("Testing: Rename chassis")
        new_name = self._suffixed("Renamed cDAQ")
        self.console.devices.rename(old_name=self.chassis_a.name, new_name=new_name)
        updated = self.client.ni.chassis.retrieve(self.chassis_a.key)
        assert updated.name == new_name, (
            f"Expected chassis name '{new_name}', got '{updated.name}'"
        )
        self.chassis_a = updated

    def test_delete_single_device(self) -> None:
        """Delete a standalone device via context menu."""
        self.log("Testing: Delete single device")
        self.console.devices.delete(self.standalone.name)
        assert _deleted(self.client.ni.devices.retrieve, self.standalone.key), (
            f"Device '{self.standalone.name}' should be deleted"
        )

    def test_delete_chassis_with_devices(self) -> None:
        """Delete a chassis; the devices it holds go with it."""
        self.log("Testing: Delete chassis with devices")
        self.console.devices.delete(self.chassis_b.name)
        assert _deleted(self.client.ni.chassis.retrieve, self.chassis_b.key), (
            f"Chassis '{self.chassis_b.name}' should be deleted"
        )
        assert _deleted(self.client.ni.devices.retrieve, self.mod_b.key), (
            f"Device '{self.mod_b.name}' should go with its chassis"
        )
        self.console.devices.wait_for_removed(self.mod_b.name)


class _WithStatus(Protocol):
    @property
    def status(self) -> _Stored | None: ...


def _status[K](retrieve: Callable[..., _WithStatus], key: K) -> _Stored | None:
    """Return the stored status of the record with key."""
    return retrieve(key, include_status=True).status


def _deleted[K](retrieve: Callable[[K], object], key: K) -> bool:
    """Return whether no record has key."""
    try:
        retrieve(key)
    except sy.NotFoundError:
        return True
    return False
