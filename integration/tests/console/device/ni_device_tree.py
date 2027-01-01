#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

from playwright.sync_api import Locator

import synnax as sy
from console.case import ConsoleCase
from console.devices import DevicesClient
from framework.hardware_case import HardwareCase
from x import random_name

CHASSIS = DevicesClient.NI_CHASSIS_PREFIX
DEVICE = DevicesClient.NI_DEVICE_PREFIX


def _shows(names: list[str], name: str) -> bool:
    """Whether a tree row in names shows name. A row also holds its status text."""
    return any(name in n for n in names)


class NIDeviceTree(HardwareCase, ConsoleCase):
    """Show NI modules under their chassis in the device tree, and group NI devices
    and chassis. Deleting the test rack deletes its chassis, devices, and groups."""

    def setup(self) -> None:
        super().setup()
        suffix = random_name()
        self.rack = self.create_test_rack(f"NI tree {suffix}")
        self.chassis_a = self._create_chassis(f"cDAQ A {suffix}")
        self.chassis_b = self._create_chassis(f"cDAQ B {suffix}")
        self.modules = self.create_test_ni_devices(
            [
                self._device(f"Mod 1 {suffix}", "NI 9205", self.chassis_a.key),
                self._device(f"Mod 2 {suffix}", "NI 9263", self.chassis_a.key),
            ]
        )
        self.standalone = self.create_test_ni_devices(
            [
                self._device(f"USB 1 {suffix}", "USB-6001"),
                self._device(f"USB 2 {suffix}", "USB-6000"),
            ]
        )

    def _create_chassis(self, name: str) -> sy.ni.chassis.Chassis:
        return self.client.ni.chassis.create(
            sy.ni.chassis.Chassis(
                rack=self.rack.key,
                name=name,
                resource_name=str(uuid4()),
                model="cDAQ-9178",
            )
        )

    def _device(
        self, name: str, model: str, chassis: sy.ni.chassis.Key | None = None
    ) -> sy.ni.device.Device:
        return sy.ni.device.Device(
            rack=self.rack.key,
            name=name,
            model=model,
            resource_name=str(uuid4()),
            chassis=chassis,
        )

    def run(self) -> None:
        self.test_modules_nest_under_chassis()
        self.test_group_standalone_devices()
        self.test_group_chassis_keeps_modules()
        self.test_move_module_to_other_chassis()

    def _expanded(self, prefix: str, name: str) -> Locator:
        """Wait for the tree item, expand it, and return it."""
        item = self.console.devices.tree.wait_for_name(prefix, name, exact=False)
        self.console.devices.tree.expand(item)
        return item

    def _nested(self, parent: Locator, prefix: str, first: str) -> list[str]:
        """Wait for first to show, then list the names under parent."""
        tree = self.console.devices.tree
        tree.wait_for_name(prefix, first, exact=False)
        return tree.list_nested_names(parent, prefix=prefix)

    def test_modules_nest_under_chassis(self) -> None:
        """The rack lists its chassis and standalone devices. Each module shows under
        its chassis, not on the rack."""
        self.log("Testing: Modules nest under their chassis")
        devices = self.console.devices
        devices.show_toolbar()
        rack = self._expanded(devices.RACK_PREFIX, self.rack.name)
        devices.tree.wait_for_name(CHASSIS, self.chassis_a.name, exact=False)
        on_rack = self._nested(rack, DEVICE, self.standalone[0].name)
        for d in self.standalone:
            assert _shows(on_rack, d.name), (
                f"'{d.name}' should be on the rack, got {on_rack}"
            )
        for m in self.modules:
            assert not _shows(on_rack, m.name), f"'{m.name}' should not be on the rack"
        chassis = self._expanded(CHASSIS, self.chassis_a.name)
        in_chassis = self._nested(chassis, DEVICE, self.modules[0].name)
        for m in self.modules:
            assert _shows(in_chassis, m.name), (
                f"'{m.name}' should be under '{self.chassis_a.name}', got {in_chassis}"
            )

    def test_group_standalone_devices(self) -> None:
        """Grouping two standalone devices puts both in a group under the rack."""
        self.log("Testing: Group standalone devices")
        tree = self.console.devices.tree
        items = [
            tree.wait_for_name(DEVICE, d.name, exact=False) for d in self.standalone
        ]
        name = f"USB group {random_name()}"
        key = tree.group(items, name)
        group = self._expanded("group:", name)
        members = self._nested(group, DEVICE, self.standalone[0].name)
        for d in self.standalone:
            assert _shows(members, d.name), (
                f"'{d.name}' should be in '{name}', got {members}"
            )
            stored = self.client.ni.devices.retrieve(d.key)
            assert str(stored.group) == key, f"'{d.name}' should be in group {key}"

    def test_group_chassis_keeps_modules(self) -> None:
        """Grouping a chassis moves it into the group with its modules under it."""
        self.log("Testing: Group a chassis")
        tree = self.console.devices.tree
        chassis = tree.wait_for_name(CHASSIS, self.chassis_a.name, exact=False)
        tree.collapse(chassis)
        name = f"Chassis group {random_name()}"
        key = tree.group([chassis], name)
        self._expanded("group:", name)
        stored = self.client.ni.chassis.retrieve(self.chassis_a.key)
        assert str(stored.group) == key, f"'{stored.name}' should be in group {key}"
        chassis = self._expanded(CHASSIS, self.chassis_a.name)
        in_chassis = self._nested(chassis, DEVICE, self.modules[0].name)
        for m in self.modules:
            assert _shows(in_chassis, m.name), (
                f"'{m.name}' should stay under '{self.chassis_a.name}', "
                f"got {in_chassis}"
            )

    def test_move_module_to_other_chassis(self) -> None:
        """A module that another client moves to a new chassis shows under it."""
        self.log("Testing: Move a module to another chassis")
        module = self.modules[1]
        self.client.ni.devices.dispatch(
            module.key,
            sy.ni.device.set(
                sy.ni.device.SetPayload(path=["chassis"], value=str(self.chassis_b.key))
            ),
        )
        chassis = self._expanded(CHASSIS, self.chassis_b.name)
        in_chassis = self._nested(chassis, DEVICE, module.name)
        assert len(in_chassis) == 1 and _shows(in_chassis, module.name), (
            f"Only '{module.name}' should be under '{self.chassis_b.name}', "
            f"got {in_chassis}"
        )
