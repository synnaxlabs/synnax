#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from console.case import ConsoleCase


class KeyboardShortcuts(ConsoleCase):
    """Test layout keyboard shortcuts."""

    NAV_DRAWER_SELECTOR = (
        ".console-nav__drawer.lyra--visible:not(.lyra--location-bottom)"
    )
    FLOATING_DRAWER_SELECTOR = (
        ".console-nav__drawer.lyra--visible.console--hover:not(.lyra--location-bottom)"
    )
    PINNED_DRAWER_SELECTOR = (
        ".console-nav__drawer.lyra--visible:not(.console--hover)"
        ":not(.lyra--location-bottom)"
    )

    TOOLBAR_SHORTCUTS = [
        ("a", "arc", "Arc"),
        ("c", "channel", "Channels"),
        ("d", "device", "Devices"),
        ("r", "range", "Ranges"),
        ("s", "status", "Statuses"),
        ("t", "task", "Tasks"),
        ("w", "project", "Projects"),
    ]

    def run(self) -> None:
        """Run all keyboard shortcut tests."""
        self.test_palette_triggers()
        self.test_rename_with_cmd_e()
        self.test_toolbar_toggle_shortcuts()

    def test_palette_triggers(self) -> None:
        """Control+Shift+P opens the command palette; Control+P opens search.

        The palette helpers open the palette by clicking its button, so these
        two triggers are otherwise never exercised.
        """
        self.log("test_palette_triggers: Opening the palette by keyboard")
        palette_input = self.page.locator(
            ".console-palette__input input[role='textbox']"
        )

        self.page.keyboard.press("Control+Shift+P")
        palette_input.wait_for(state="visible", timeout=5000)
        assert palette_input.input_value() == ">", (
            "the command trigger should prefill the command prefix, got "
            f"{palette_input.input_value()!r}"
        )
        self.page.keyboard.press("Escape")
        palette_input.wait_for(state="hidden", timeout=5000)

        self.page.keyboard.press("Control+P")
        palette_input.wait_for(state="visible", timeout=5000)
        assert palette_input.input_value() == "", (
            "the search trigger should open the palette empty, got "
            f"{palette_input.input_value()!r}"
        )
        self.page.keyboard.press("Escape")
        palette_input.wait_for(state="hidden", timeout=5000)

    def test_rename_with_cmd_e(self) -> None:
        """Should enter rename mode with Cmd+E."""
        self.log("test_rename_with_cmd_e: Creating and renaming a tab with Cmd+E")
        console = self.console

        # Create a page
        original_name = "Rename Via Shortcut"
        console.pages.create_by_type("lineplot", original_name)
        self._cleanup_pages.append(original_name)

        # Verify tab exists
        tab = console.layout.get_tab(original_name)
        assert tab.is_visible(), f"Tab '{original_name}' should be visible"

        # Press Cmd+E to enter rename mode
        self.page.keyboard.press("ControlOrMeta+e")
        self.page.wait_for_timeout(200)

        # Type new name and confirm
        new_name = "Renamed Via Cmd E"
        self.page.keyboard.type(new_name)
        self.page.keyboard.press("Enter")
        self.page.wait_for_timeout(200)
        self._cleanup_pages.remove(original_name)
        self._cleanup_pages.append(new_name)

        # Verify new name is visible
        new_tab = console.layout.get_tab(new_name)
        assert new_tab.is_visible(), f"Tab '{new_name}' should be visible after rename"

        # Clean up
        console.layout.close_tab(new_name)
        self.log("test_rename_with_cmd_e: PASSED")

    def test_toolbar_toggle_shortcuts(self) -> None:
        """Should show, pin, and hide each toolbar via its keyboard shortcut."""
        self.console.layout.close_left_toolbar()
        floating_drawer = self.page.locator(self.FLOATING_DRAWER_SELECTOR)
        pinned_drawer = self.page.locator(self.PINNED_DRAWER_SELECTOR)
        nav_drawer = self.page.locator(self.NAV_DRAWER_SELECTOR)

        for key, icon, label in self.TOOLBAR_SHORTCUTS:
            self.log(f"test_toolbar_toggle: {label} toolbar with '{key.upper()}'")

            btn = self.page.locator(
                f"button.console-main-nav__item:has(svg.lyra-icon--{icon})"
            )

            # Single press to show floating toolbar
            self.page.keyboard.press(key)
            floating_drawer.wait_for(state="visible", timeout=5000)
            assert "lyra--selected" in (btn.get_attribute("class") or ""), (
                f"{label} nav button should be selected after single press"
            )

            # Double press to pin the toolbar
            self.page.keyboard.press(key)
            self.page.keyboard.press(key)
            pinned_drawer.wait_for(state="visible", timeout=5000)
            floating_drawer.wait_for(state="hidden", timeout=5000)
            assert "lyra--selected" in (btn.get_attribute("class") or ""), (
                f"{label} nav button should be selected after double press"
            )

            # Click the nav button to close the pinned toolbar
            btn.click()
            nav_drawer.wait_for(state="hidden", timeout=5000)

            self.log(f"test_toolbar_toggle: {label} toolbar PASSED")
