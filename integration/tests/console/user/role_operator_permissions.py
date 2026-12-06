#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Test that Operator can actuate controls but cannot restructure or configure."""

from console.schematic.schematic import Schematic
from tests.console.user.role_case import ReadOnlyPanelCase


class RoleOperatorPermissions(ReadOnlyPanelCase):
    """Operator holds framer and range writes, and retrieve on everything else."""

    role_name = "Operator"

    def run(self) -> None:
        self.owner_creates_pages()
        self.log_in_as_role()
        self.assert_badge_names_role()
        self.assert_users_page_hidden()
        self.creation_commands_are_hidden()
        self.mosaic_is_static()
        self.tab_menu_offers_no_writes()
        self.visualizations_are_read_only()
        self.operator_can_actuate()

    def creation_commands_are_hidden(self) -> None:
        for command in (
            "Create project",
            "Create schematic",
            "Create line plot",
            "Create channel",
        ):
            self.assert_command_hidden(command)

    def operator_can_actuate(self) -> None:
        """Schematic control is a framer write, which Operator holds in full."""
        schematic = self.console.pages.bind_open(Schematic, self.schematic_name)

        self.log("Testing: Operator sends an f64 setpoint")
        setpoint = schematic.find_symbol(self.setpoint())
        setpoint.set_value(7.89)
        self.wait_for_eq(self.f64_channel, 7.89)

        self.log("Testing: Operator opens and closes a valve")
        valve = schematic.find_symbol(self.valve())
        # The channel has no value yet, so the first click asks which command to send.
        valve.press()
        valve.choose_command("Open")
        self.wait_for_eq(self.valve_channel, 1)
        valve.press()
        self.wait_for_eq(self.valve_channel, 0)
