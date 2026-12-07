#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Test that Viewer role has read-only permissions and cannot actuate controls."""

from console.schematic.schematic import Schematic
from tests.console.user.role_case import ReadOnlyPanelCase


class RoleViewerPermissions(ReadOnlyPanelCase):
    """Viewer holds retrieve on everything and no write anywhere."""

    role_name = "Viewer"

    def run(self) -> None:
        self.owner_creates_and_actuates()
        self.log_in_as_role()
        self.assert_badge_names_role()
        self.assert_users_page_hidden()
        self.creation_commands_are_hidden()
        self.mosaic_is_static()
        self.tab_menu_offers_no_writes()
        self.visualizations_are_read_only()
        self.viewer_cannot_actuate()

    def owner_creates_and_actuates(self) -> None:
        """As Owner: build the pages, prove control works, leave the tabs open."""
        setpoint, valve = self.owner_creates_pages()

        self.log("Testing: Owner sends f64 setpoint")
        setpoint.set_value(1.23)
        self.wait_for_eq(self.f64_channel, 1.23)

        self.log("Testing: Owner opens valve")
        # The channel has no value yet, so the first click asks which command to send.
        valve.press()
        valve.choose_command("Open")
        self.wait_for_eq(self.valve_channel, 1)
        valve.press()
        self.wait_for_eq(self.valve_channel, 0)

    def creation_commands_are_hidden(self) -> None:
        for command in (
            "Create project",
            "Create line plot",
            "Create channel",
            "Create schematic",
            "Create range",
        ):
            self.assert_command_hidden(command)

    def viewer_cannot_actuate(self) -> None:
        """A Viewer holds no framer create, so control affordances are gone."""
        schematic = self.console.pages.bind_open(Schematic, self.schematic_name)

        assert not schematic.has_control_toggle(), (
            "schematic offers control acquisition to a Viewer, who cannot write framer"
        )

        self.log("Testing: Viewer tries to send f64 value")
        setpoint = schematic.find_symbol(self.setpoint())
        setpoint.set_value(4.56)
        self.wait_for_eq(self.f64_channel, 1.23, timeout=0)

        self.log("Testing: Viewer tries to open valve")
        valve = schematic.find_symbol(self.valve())
        valve.press()
        self.wait_for_eq(self.valve_channel, 0, timeout=0)
        assert not self.console.layout.check_for_errors("Failed to acquire control"), (
            "a Viewer's press opened a writer that the Core denied"
        )
