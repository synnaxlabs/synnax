#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from playwright.sync_api import expect

import synnax as sy
from console.case import ConsoleCase
from x import random_name


class ScaleLifecycle(ConsoleCase):
    """Test creating, editing, finding, and deleting a scale in the Library."""

    name: str
    serial_number: str

    def setup(self) -> None:
        super().setup()
        self.name = random_name()
        self.serial_number = random_name()

    def teardown(self) -> None:
        with self._try_to("delete the scale"):
            stale = self.client.scales.retrieve(names=[self.name])
            if stale:
                self.client.scales.delete([s.key for s in stale])
        super().teardown()

    def run(self) -> None:
        self.test_create()
        self.test_edit()
        self.test_refuse_equal_readings()
        self.test_find_by_serial_number()
        self.test_rename()
        self.test_delete()

    def test_create(self) -> None:
        """Test that a new scale goes through two points."""
        self.log("Testing: Create scale")
        created = self.console.scales.create(self.name)
        assert created.input_unit == "V"
        assert created.curve.type == "map"

    def test_edit(self) -> None:
        """Test that each edit in place reaches the Core."""
        self.log("Testing: Edit a scale in place")
        scales = self.console.scales
        scales.set_field(self.name, "Reading at point 1", "0.5")
        scales.set_field(self.name, "Value at point 2", "5000")
        scales.set_field(self.name, "Serial number", self.serial_number)
        curve = sy.curve.map((0.5, 10), (0, 5000))
        scales.wait_for(
            self.name,
            lambda s: s.curve == curve and s.serial_number == self.serial_number,
            f"The Core did not store the edits to {self.name}",
        )

    def test_refuse_equal_readings(self) -> None:
        """Test that a point with the reading of the other one stays unsent."""
        self.log("Testing: Refuse two points at one reading")
        scales = self.console.scales
        scales.set_field(self.name, "Reading at point 1", "10")
        field = scales.fields(self.name).get_by_label("Reading at point 1", exact=True)
        expect(field).to_have_attribute("aria-invalid", "true")
        stored = self.client.scales.retrieve(names=[self.name])[0]
        assert stored.curve == sy.curve.map((0.5, 10), (0, 5000))
        scales.set_field(self.name, "Reading at point 1", "0.5")

    def test_find_by_serial_number(self) -> None:
        """Test that a search for the serial number of a sensor finds its scale."""
        self.log("Testing: Find a scale by serial number")
        scales = self.console.scales
        scales.search(self.serial_number)
        expect(scales.item(self.name)).to_be_visible(timeout=5000)

    def test_rename(self) -> None:
        """Test renaming a scale from its menu."""
        self.log("Testing: Rename scale")
        new_name = random_name()
        self.console.scales.search(self.name)
        self.console.scales.rename(old_name=self.name, new_name=new_name)
        self.name = new_name

    def test_delete(self) -> None:
        """Test deleting a scale from its menu."""
        self.log("Testing: Delete scale")
        self.console.scales.search(self.name)
        self.console.scales.delete(self.name)
