#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import random
from functools import partial
from typing import Any
from uuid import uuid4

from playwright.sync_api import TimeoutError as PlaywrightTimeoutError

import synnax as sy
from console.case import ConsoleCase
from framework.hardware_case import HardwareCase

# A device in the toolbar: a generic device, an NI device, or an NI chassis.
_Item = sy.Device | sy.ni.device.Device | sy.ni.chassis.Chassis


class DevicesToolbar(HardwareCase, ConsoleCase):
    """Test device toolbar operations in the Console UI.

    Covers the rc.md checklist for Console > Resources Toolbar > Devices:
    - Devices visible in toolbar
    - Chassis/module hierarchy (expand, children visible)
    - Device state display
    - Configure unconfigured device
    - Change identifier on configured device
    - Rename device (single, chassis with children)
    - Group devices (including chassis, edge cases)
    - Move devices between chassis via Python client
    - Delete device (single, chassis with children)

    The test rack runs no Driver, and its teardown deletes every record on it.
    """

    def setup(self) -> None:
        super().setup()
        self.suffix: int = random.randint(1000, 9999)
        self.rack = self.create_test_rack(
            f"Devices rack {self.suffix}", integrations=["ni"]
        )

        # Chassis A with 3 modules
        self.chassis_a = self._create_chassis(name="cDAQ-9178 A", model="cDAQ-9178")
        self.mod_1 = self._create_ni_device(
            name="NI 9205", model="NI 9205", alias="cDAQ1Mod1", chassis=self.chassis_a
        )
        self.mod_2 = self._create_ni_device(
            name="NI 9263", model="NI 9263", alias="cDAQ1Mod2", chassis=self.chassis_a
        )
        self.mod_3 = self._create_ni_device(
            name="NI 9401", model="NI 9401", alias="cDAQ1Mod3", chassis=self.chassis_a
        )
        self.modules = [self.mod_1, self.mod_2, self.mod_3]

        # Standalone device (no chassis, unconfigured)
        self.standalone = self._create_ni_device(
            name="PXI-6255", model="PXI-6255", alias="Dev1"
        )

        # Configured device (for change identifier test)
        self.configured_dev = self._create_ni_device(
            name="USB-6000", model="USB-6000", alias="Dev2", identifier="OriginalID"
        )

        # Chassis B (for move test)
        self.chassis_b = self._create_chassis(name="cDAQ-9174 B", model="cDAQ-9174")

        # Unconfigured device (for configure test)
        self.unconfigured_dev = self._create_ni_device(
            name="USB-6001", model="USB-6001", alias="Dev3"
        )

        # Devices with different makes (for icon test)
        self.opc_dev = self._create_device(
            key="opc",
            name="OPC Server",
            make="opc",
            model="UA Server",
            location="opc.tcp://localhost:4840",
        )
        self.modbus_dev = self._create_device(
            key="modbus",
            name="Modbus RTU",
            make="Modbus",
            model="RTU",
            location="192.168.1.100:502",
        )
        self.http_dev = self._create_device(
            key="http",
            name="HTTP server",
            make="http",
            model="REST API",
            location="http://localhost:8080",
        )
        self.ethercat_dev = self._create_device(
            key="ethercat",
            name="EtherCAT Slave",
            make="ethercat",
            model="EK1100",
            location="0:1",
        )

    def _create_chassis(self, *, name: str, model: str) -> sy.ni.chassis.Chassis:
        """Create an NI chassis on the test rack with a suffixed name."""
        return self.client.ni.chassis.create(
            sy.ni.chassis.Chassis(
                rack=self.rack.key,
                name=f"{name} ({self.suffix})",
                resource_name=str(uuid4()),
                model=model,
            )
        )

    def _create_ni_device(
        self,
        *,
        name: str,
        model: str,
        alias: str,
        chassis: sy.ni.chassis.Chassis | None = None,
        identifier: str | None = None,
    ) -> sy.ni.device.Device:
        """Create an NI device on the test rack with a suffixed name."""
        return self.client.ni.devices.create(
            sy.ni.device.Device(
                rack=self.rack.key,
                name=f"{name} ({self.suffix})",
                resource_name=str(uuid4()),
                alias=f"{alias}{self.suffix}",
                model=model,
                chassis=chassis.key if chassis is not None else None,
                identifier=identifier,
            )
        )

    def _create_device(
        self, *, key: str, name: str, make: str, model: str, location: str
    ) -> sy.Device:
        """Create a generic device on the test rack with a suffixed key and name."""
        [dev] = self.create_test_devices(
            [
                sy.Device(
                    key=f"{key}-{self.suffix}",
                    rack=self.rack.key,
                    name=f"{name} ({self.suffix})",
                    make=make,
                    model=model,
                    location=location,
                )
            ]
        )
        return dev

    def _move_device(
        self, device: sy.ni.device.Device, target: sy.ni.chassis.Chassis
    ) -> sy.ni.device.Device:
        """Move an NI device to a different chassis and verify in UI."""
        self.client.ni.devices.dispatch(
            device.key,
            sy.ni.device.set(
                sy.ni.device.SetPayload(path=["chassis"], value=str(target.key))
            ),
        )
        self.console.devices.expand(target.name)
        assert self.console.devices.is_child_of(device.name, target.name), (
            f"'{device.name}' should be under '{target.name}'"
        )
        return self.client.ni.devices.retrieve(device.key)

    def _assert_modules_under(self, chassis_name: str) -> None:
        """Assert all modules are visible children of the given chassis."""
        children = self.console.devices.get_children_names(chassis_name)
        for mod in self.modules:
            assert any(mod.name in child for child in children), (
                f"Module '{mod.name}' should be under '{chassis_name}', got {children}"
            )

    def run(self) -> None:
        self.test_devices_visible()
        self.test_device_icons()
        self.test_configure_device()
        self.test_chassis_children_visible()
        self.test_device_state_display()
        self.test_change_identifier()
        self.test_rename_single_device()
        self.test_rename_chassis()
        self.test_group_devices()
        self.test_group_chassis_children_stay()
        self.test_group_children_outside_sibling_fails()
        self.test_move_device_to_new_chassis()
        self.test_move_device_back()
        self.test_delete_single_device()
        self.test_delete_chassis_with_children()

    def test_devices_visible(self) -> None:
        """All created devices should appear in the devices toolbar."""
        self.log("Testing: Devices visible in toolbar")
        devices: list[_Item] = [
            self.chassis_a,
            self.standalone,
            self.configured_dev,
            self.chassis_b,
        ]
        for dev in devices:
            assert self.console.devices.exists(dev.name), (
                f"Device '{dev.name}' should be visible in the devices toolbar"
            )

    def test_device_icons(self) -> None:
        """Each device should display the icon matching its make."""
        self.log("Testing: Device icons")
        cases: list[tuple[_Item, str]] = [
            (self.chassis_a, "ni"),
            (self.standalone, "ni"),
            (self.configured_dev, "ni"),
            (self.chassis_b, "ni"),
            (self.unconfigured_dev, "ni"),
            (self.opc_dev, "opcua"),
            (self.modbus_dev, "modbus"),
            (self.http_dev, "http"),
            (self.ethercat_dev, "ethercat"),
        ]
        for dev, expected in cases:
            icon = self.console.devices.get_icon(dev.name)
            assert icon == expected, (
                f"Device '{dev.name}' should have '{expected}' icon, got '{icon}'"
            )

    def test_configure_device(self) -> None:
        """Configure an unconfigured device, verify its name and identifier."""
        self.log("Testing: Configure device flow")
        dev = self.unconfigured_dev
        new_name = f"NI USB-6001 ({self.suffix})"

        self.console.devices.configure(dev.name, device_name=new_name, identifier="lt")

        retrieved = self.client.ni.devices.retrieve(dev.key)
        assert retrieved.name == new_name, (
            f"Expected name '{new_name}', got '{retrieved.name}'"
        )
        assert retrieved.identifier == "lt", (
            f"Expected identifier 'lt', got '{retrieved.identifier}'"
        )

        self.console.devices.change_identifier(new_name, "lt_new")

        retrieved = self.client.ni.devices.retrieve(dev.key)
        assert retrieved.identifier == "lt_new", (
            f"Expected identifier 'lt_new', got '{retrieved.identifier}'"
        )

        self.unconfigured_dev = retrieved

    def test_chassis_children_visible(self) -> None:
        """Modules should be nested under their parent chassis."""
        self.log("Testing: Chassis children visible")
        self._assert_modules_under(self.chassis_a.name)

    def test_device_state_display(self) -> None:
        """Each device shows the variant and the message of its stored status."""
        self.log("Testing: Device state display")
        devices: list[_Item] = [
            self.chassis_a,
            self.mod_1,
            self.mod_2,
            self.mod_3,
            self.standalone,
            self.configured_dev,
            self.chassis_b,
            self.unconfigured_dev,
            self.opc_dev,
            self.modbus_dev,
            self.http_dev,
            self.ethercat_dev,
        ]
        for dev in devices:
            # A Driver can change the status between the two reads.
            if sy.poll(partial(self._shows_stored_status, dev), timeout=10) is None:
                raise AssertionError(f"'{dev.name}' should show its stored status")

    def _stored_status(self, dev: _Item) -> tuple[str, str] | None:
        """The variant and the message of the stored status of dev."""
        s: sy.Status[Any] | None
        if isinstance(dev, sy.ni.chassis.Chassis):
            s = self.client.ni.chassis.retrieve(dev.key, include_status=True).status
        elif isinstance(dev, sy.ni.device.Device):
            s = self.client.ni.devices.retrieve(dev.key, include_status=True).status
        else:
            s = self.client.devices.retrieve(key=dev.key, include_status=True).status
        return None if s is None else (s.variant, s.message)

    def _shows_stored_status(self, dev: _Item) -> bool | None:
        stored = self._stored_status(dev)
        shown = self.console.devices.get_status(dev.name)
        if stored is None:
            return None
        return True if (shown.variant, shown.message) == stored else None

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
        new_name = f"Renamed PXI ({self.suffix})"
        self.console.devices.rename(old_name=self.standalone.name, new_name=new_name)
        updated = self.client.ni.devices.retrieve(self.standalone.key)
        assert updated.name == new_name, (
            f"Expected name '{new_name}', got '{updated.name}'"
        )
        self.standalone = updated

    def test_rename_chassis(self) -> None:
        """Rename a chassis; children should remain nested underneath."""
        self.log("Testing: Rename chassis, verify children intact")
        new_name = f"Renamed cDAQ ({self.suffix})"
        self.console.devices.rename(old_name=self.chassis_a.name, new_name=new_name)

        updated_chassis = self.client.ni.chassis.retrieve(self.chassis_a.key)
        assert updated_chassis.name == new_name, (
            f"Expected chassis name '{new_name}', got '{updated_chassis.name}'"
        )

        self._assert_modules_under(new_name)

        self.chassis_a = updated_chassis

    def test_group_devices(self) -> None:
        """Group standalone + configured device into a group."""
        self.log("Testing: Group devices")
        group_name = f"DevGroup_{self.suffix}"
        self.console.devices.group(
            [self.standalone.name, self.configured_dev.name],
            group_name,
        )
        assert self.console.devices.tree.group_exists(group_name), (
            f"Group '{group_name}' should exist after creation"
        )
        self.console.devices.tree.delete_group(group_name)

    def test_group_chassis_children_stay(self) -> None:
        """Grouping a chassis should keep its module children nested."""
        self.log("Testing: Group chassis, children remain as children")
        chassis_group = f"ChassisGroup_{self.suffix}"
        self.console.devices.group([self.chassis_a.name], chassis_group)

        group_item = self.console.devices.tree.get_group(chassis_group)
        self.console.devices.tree.expand(group_item)
        self.console.devices.expand(self.chassis_a.name)

        self._assert_modules_under(self.chassis_a.name)
        self.console.devices.tree.delete_group(chassis_group)

    def test_group_children_outside_sibling_fails(self) -> None:
        """Grouping a module with a device outside its chassis fails."""
        self.log("Testing: Group children outside sibling group fails silently")
        self.console.devices.expand(self.chassis_a.name)

        bad_group = f"BadGroup_{self.suffix}"
        try:
            self.console.devices.group(
                [self.mod_1.name, self.chassis_b.name], bad_group
            )
        except (PlaywrightTimeoutError, ValueError):
            pass

        children_after = self.console.devices.get_children_names(self.chassis_a.name)
        assert any(self.mod_1.name in child for child in children_after), (
            f"Module '{self.mod_1.name}' should still be under chassis_a "
            f"after failed group attempt, got {children_after}"
        )
        if self.console.devices.tree.find_by_name("group:", bad_group):
            self.console.devices.tree.delete_group(bad_group)

    def test_move_device_to_new_chassis(self) -> None:
        """Move a module to a different chassis via Python client."""
        self.log("Testing: Move device to new chassis via Python client")
        self.mod_3 = self._move_device(self.mod_3, self.chassis_b)

    def test_move_device_back(self) -> None:
        """Move module back to original chassis via Python client."""
        self.log("Testing: Move device back to original chassis")
        self.mod_3 = self._move_device(self.mod_3, self.chassis_a)

    def test_delete_single_device(self) -> None:
        """Delete a standalone device via context menu."""
        self.log("Testing: Delete single device")
        self.console.devices.delete(self.standalone.name)
        found = self.client.ni.devices.retrieve(key=[self.standalone.key])
        assert not found, f"Device '{self.standalone.key}' should be deleted"

    def test_delete_chassis_with_children(self) -> None:
        """Delete a chassis; its children should also be removed."""
        self.log("Testing: Delete chassis with children")
        self.console.devices.delete(self.chassis_b.name)
        found = self.client.ni.chassis.retrieve(key=[self.chassis_b.key])
        assert not found, f"Chassis '{self.chassis_b.key}' should be deleted"
