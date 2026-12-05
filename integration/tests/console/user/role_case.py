#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Shared base for role permission tests."""

import synnax as sy
from console.case import ConsoleCase
from console.plot import Plot
from console.schematic import Setpoint, Valve
from console.schematic.schematic import Schematic
from console.table import Table
from x import random_name

PASSWORD = "testpassword123"


class RoleCase(ConsoleCase):
    """Base for role permission tests.

    Subclasses set ``role_name``; ``log_in_as_role`` registers a fresh user
    with that role and logs in as them.
    """

    role_name: str

    def log_in_as_role(self) -> str:
        """Register a fresh user with ``role_name`` and log in as them.

        :returns: The generated username.
        """
        username = f"{self.role_name.lower()}_{random_name()}"
        self.log(f"Registering {self.role_name} user: {username}")
        self.console.access.register_user(
            username=username,
            name=self.role_name,
            password=PASSWORD,
            role_name=self.role_name,
        )

        self.log(f"Logging out and logging in as {username}")
        self.console.access.log_out()
        self.console.access.log_in(username=username, password=PASSWORD)

        user_badge = self.page.get_by_text(self.role_name, exact=True)
        user_badge.wait_for(state="visible", timeout=10000)
        return username

    def assert_badge_names_role(self) -> None:
        """Assert the user badge reports ``role_name`` for the current session."""
        self.log("Checking the user badge names the role")
        role = self.console.access.get_current_role()
        assert role == self.role_name, (
            f"badge shows role {role!r}, expected {self.role_name!r}"
        )

    def assert_users_page_hidden(self) -> None:
        """Assert Settings does not show the Users page to the current user.

        The page is gated on update permission for users, so only an Owner
        sees it.
        """
        self.log("Checking the Users page stays hidden")
        assert not self.console.access.users_page_visible(), (
            f"Users page is visible to {self.role_name}"
        )

    def assert_command_available(self, command: str) -> None:
        """Assert a command palette entry is offered to the current user."""
        self.log(f"Checking command is available: {command}")
        assert self.console.layout.command_exists(command), (
            f"{command!r} should be available to {self.role_name}"
        )

    def assert_command_hidden(self, command: str) -> None:
        """Assert a command palette entry is hidden from the current user."""
        self.log(f"Checking command is hidden: {command}")
        assert not self.console.layout.command_exists(command), (
            f"{command!r} should be hidden from {self.role_name}"
        )


class ReadOnlyPanelCase(RoleCase):
    """Base for roles that cannot write panels.

    As Owner, ``owner_creates_pages`` builds a table, a line plot, and a schematic
    with a setpoint and a valve, and leaves their tabs open for the role to view.
    """

    def setup(self) -> None:
        prefix = f"{self.role_name.lower()}_perm"
        self.f64_channel = self._create_channel(f"{prefix}_f64", sy.DataType.FLOAT64)
        self.valve_channel = self._create_channel(f"{prefix}_vlv", sy.DataType.UINT8)
        self.schematic_name = f"{prefix}_schematic"
        self.plot_name = f"{prefix}_plot"
        self.table_name = f"{prefix}_table"
        self.subscribe([self.f64_channel, self.valve_channel])
        super().setup()

    def _create_channel(self, prefix: str, data_type: sy.DataType) -> str:
        """Creates a channel and its index, and returns the name of the channel."""
        idx = self.client.channels.create(
            name=f"{prefix}_idx_{random_name()}",
            is_index=True,
            retrieve_if_name_exists=True,
        )
        name = f"{prefix}_{random_name()}"
        self.client.channels.create(
            name=name,
            data_type=data_type,
            index=idx.key,
            retrieve_if_name_exists=True,
        )
        return name

    def setpoint(self) -> Setpoint:
        return Setpoint(label=self.f64_channel, channel_name=self.f64_channel)

    def valve(self) -> Valve:
        return Valve(
            label=self.valve_channel,
            state_channel=self.valve_channel,
            command_channel=self.valve_channel,
        )

    def owner_creates_pages(self) -> tuple[Setpoint, Valve]:
        """As Owner: build the pages and leave their tabs open.

        A role that cannot write a panel cannot open a tab in it, so anything it views
        has to already be open in a panel an Engineer or Owner built.

        :returns: The setpoint and the valve on the schematic.
        """
        table = self.console.pages.create(Table, self.table_name)
        self._cleanup_pages.append(table.page_name)
        plot = self.console.pages.create(Plot, self.plot_name)
        self._cleanup_pages.append(plot.page_name)
        schematic = self.console.pages.create(Schematic, self.schematic_name)
        self._cleanup_pages.append(schematic.page_name)
        setpoint = schematic.create_symbol(self.setpoint())
        setpoint.move(delta_x=-200, delta_y=0)
        valve = schematic.create_symbol(self.valve())
        valve.move(delta_x=200, delta_y=0)
        return setpoint, valve

    def mosaic_is_static(self) -> None:
        """The role cannot write panels, so no structural affordance appears."""
        self.console.layout.get_read_only_tab(self.schematic_name).wait_for(
            state="visible", timeout=10000
        )
        assert not self.console.layout.tab_is_closable(self.schematic_name), (
            f"tab offers a close button to {self.role_name}, who cannot write the panel"
        )
        assert self.console.layout.mosaic_is_static(), (
            f"mosaic offers a structural write to {self.role_name}"
        )

    def tab_menu_offers_no_writes(self) -> None:
        """Renaming or moving a tab rewrites the panel, which the role cannot."""
        for option in ("Rename", "Move to panel", "Move to new window"):
            assert not self.console.layout.tab_menu_has_option(
                self.schematic_name, option
            ), f"tab menu offers {option!r} to {self.role_name}, who cannot write it"

    def visualizations_are_read_only(self) -> None:
        """Editing a plot or a table is a write on it, which the role cannot."""
        self.console.layout.select_tab(self.plot_name)
        self.console.layout.show_visualization_toolbar()
        assert self.console.layout.get_by_text("Axes", exact=True).count() == 0, (
            f"line plot offers editing tabs to {self.role_name}, who cannot write it"
        )
        self.console.layout.select_tab(self.table_name)
        self.console.layout.get_by_text(f"{self.table_name} is not editable").wait_for(
            state="visible", timeout=10000
        )
        self.console.layout.hide_visualization_toolbar()
        self.console.layout.select_tab(self.schematic_name)
