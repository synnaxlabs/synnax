#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Symbol Toolbar client for managing symbol groups and symbols."""

from playwright.sync_api import Locator, TimeoutError as PlaywrightTimeoutError
from pydantic import JsonValue

from console.layout import LayoutClient
from console.notifications import click_past
from console.schematic.symbol_editor import SymbolEditor
from framework.utils import read_json_object


class SymbolToolbar:
    """Client for interacting with the Schematic Symbols toolbar."""

    def __init__(self, layout: LayoutClient):
        self.page = layout.page
        self.layout = layout
        self.ctx_menu = layout.ctx_menu
        self.notifications = layout.notifications

    @property
    def toolbar(self) -> Locator:
        """Get the symbols tab: the group list and the symbols of the picked group."""
        return self.page.locator(".console-schematic__symbols")

    @property
    def group_list(self) -> Locator:
        """Get the list of symbol groups down the left edge of the symbols tab."""
        return self.page.locator(".console-schematic__symbols-groups")

    @property
    def search(self) -> Locator:
        """Get the symbol search field in the toolbar header."""
        return self.page.get_by_placeholder("Search symbols", exact=True)

    def show(self) -> None:
        """Show the visualization toolbar with symbol search."""
        self.layout.show_visualization_toolbar()

    def _select_symbols_tab(self) -> None:
        tab = self.page.get_by_text("Symbols", exact=True).first
        tab.wait_for(state="visible", timeout=5000)
        click_past(tab)

    def _group_item(self, name: str) -> Locator:
        return self.group_list.locator(
            ".console-schematic__symbols-groups-item"
        ).filter(has=self.page.get_by_text(name, exact=True))

    def _open_new_group(self) -> Locator:
        """Open the New group dialog and return its name input."""
        self.show()
        self._select_symbols_tab()
        new_group = self.group_list.get_by_role("button", name="New group", exact=True)
        new_group.wait_for(state="visible", timeout=5000)
        click_past(new_group)
        name_input = self.layout.locator("input[placeholder='Name']")
        self.layout.wait_for_visible(name_input)
        return name_input

    def select_group(self, name: str) -> None:
        """Select a symbol group by name."""
        self.show()
        # Callers click the toolbar next through the hit test.
        self.notifications.close_all()
        self._select_symbols_tab()
        self.layout.wait_for_visible(self.group_list)

        group_btn = self._group_item(name)
        self.layout.wait_for_visible(group_btn)
        click_past(group_btn)

    def create_group(self, name: str) -> None:
        """Create a new symbol group via New group at the end of the group list."""
        name_input = self._open_new_group()
        name_input.fill(name)
        click_past(self.layout.dialog.get_by_role("button", name="Create", exact=True))
        self.layout.wait_for_hidden(name_input)

        self.show()
        group_btn = self._group_item(name)
        self.layout.wait_for_visible(group_btn)

    def _rename_inline(self, target: Locator, new_name: str) -> None:
        """Complete an in-place rename started from a context menu."""
        self.ctx_menu.action(target, "Rename")
        editable = self.page.locator(".lyra-text--editable[contenteditable='true']")
        editable.wait_for(state="visible", timeout=5000)
        editable.fill(new_name)
        self.page.keyboard.press("Enter")
        self.layout.wait_for_hidden(self.page.locator("[contenteditable='true']"))

    def rename_group(self, old_name: str, new_name: str) -> None:
        """Rename a symbol group via context menu (in-place edit)."""
        self.select_group(old_name)

        group_btn = self._group_item(old_name)
        self._rename_inline(group_btn, new_name)

        renamed_btn = self._group_item(new_name)
        self.layout.wait_for_visible(renamed_btn)

    def delete_group(self, name: str) -> None:
        """Delete a symbol group via context menu."""
        self.show()
        group_btn = self._group_item(name)
        self.layout.wait_for_visible(group_btn)
        self.ctx_menu.action(group_btn, "Delete")

        confirm_btn = self.page.get_by_role("button", name="Delete")
        confirm_btn.wait_for(state="visible", timeout=3000)
        confirm_btn.click()
        confirm_btn.wait_for(state="hidden", timeout=3000)

        self.layout.wait_for_hidden(group_btn)

    def group_exists(self, name: str) -> bool:
        """Check if a symbol group exists."""
        try:
            self.show()
            self.layout.wait_for_visible(self.group_list)
            group_btn = self._group_item(name)
            self.layout.wait_for_visible(group_btn)
            return True
        except PlaywrightTimeoutError:
            return False

    def wait_for_group_removed(self, name: str) -> None:
        """Wait for a symbol group to be hidden/removed."""
        group_btn = self._group_item(name)
        self.layout.wait_for_hidden(group_btn)

    def create_symbol(self) -> SymbolEditor:
        """Open the symbol editor from the New symbol cell of the selected group."""
        new_symbol = self.toolbar.get_by_role("button", name="New symbol", exact=True)
        new_symbol.wait_for(state="visible", timeout=5000)
        click_past(new_symbol)

        editor = SymbolEditor(self.layout)
        editor.wait_for_open()
        return editor

    def get_symbol(self, name: str) -> Locator:
        """Get a symbol locator by name."""
        return self.toolbar.locator(".console-schematic-symbols__button").filter(
            has_text=name
        )

    def symbol_exists(self, name: str, *, select_group: str | None = None) -> bool:
        """Check if a symbol exists in the current group.

        :param name: The symbol name to search for.
        :param select_group: Optional group name to select before searching.
        """
        if select_group is not None:
            self.select_group(select_group)
            symbol_container = self.toolbar.locator(
                ".console-schematic-symbols__button"
            )
            symbol_container.first.wait_for(state="attached", timeout=3000)

        symbol = self.get_symbol(name)
        try:
            symbol.wait_for(state="visible", timeout=3000)
            return True
        except PlaywrightTimeoutError:
            return False

    def wait_for_symbol_removed(self, name: str) -> None:
        symbol = self.get_symbol(name)
        symbol.wait_for(state="hidden", timeout=5000)

    def rename_symbol(self, old_name: str, new_name: str) -> None:
        """Rename a symbol via context menu (in-place edit)."""
        symbol = self.get_symbol(old_name)
        self._rename_inline(symbol, new_name)

    def edit_symbol(self, name: str) -> SymbolEditor:
        """Open the symbol editor for an existing symbol via context menu."""
        symbol = self.get_symbol(name)
        self.ctx_menu.action(symbol, "Edit")

        editor = SymbolEditor(self.layout)
        editor.wait_for_open()
        return editor

    def delete_symbol(self, name: str) -> None:
        """Delete a symbol via context menu."""
        symbol = self.get_symbol(name)
        self.ctx_menu.action(symbol, "Delete")

        confirm_btn = self.page.get_by_role("button", name="Delete", exact=True)
        if confirm_btn.count() > 0:
            confirm_btn.click()

        symbol.wait_for(state="hidden", timeout=5000)

    def import_symbol(self, path: str) -> None:
        """Import a symbol envelope into the selected group.

        Opens the editor of a new symbol and picks the file through its Import
        symbol action. Only drives the file chooser; callers assert the outcome via
        ``symbol_exists`` or the notifications client. Requires a user-created group
        to be selected, because only those end in a New symbol cell.

        :param path: Path to the symbol JSON file to import.
        """
        self.create_symbol()
        button = self.layout.dialog.get_by_role(
            "button", name="Import symbol", exact=True
        )
        with self.page.expect_file_chooser() as fc_info:
            click_past(button)
        fc_info.value.set_files(path)

    def import_group(self, zip_path: str) -> None:
        """Import a symbol group bundle zip through Import group in New group.

        Only drives the modal and file chooser; callers assert the outcome via
        ``group_exists`` or the notifications client.

        :param zip_path: Path to the bundle zip to import.
        """
        self._open_new_group()
        button = self.layout.dialog.get_by_role(
            "button", name="Import group", exact=True
        )
        button.wait_for(state="visible", timeout=5000)
        click_past(button)
        zone = self.layout.dialog.get_by_text("Drop a .zip or folder here")
        self.layout.wait_for_visible(zone)
        with self.page.expect_file_chooser() as fc_info:
            zone.click()
        fc_info.value.set_files(zip_path)

    def export_group(self, name: str) -> str:
        """Export a symbol group via context menu and return the saved zip path."""
        self.show()
        group_btn = self._group_item(name)
        self.layout.wait_for_visible(group_btn)
        self.ctx_menu.open_on(group_btn)
        return self.layout.download(
            lambda: self.ctx_menu.click_option("Export"),
            f"{name}_export.zip",
            timeout=10000,
        )

    def export_symbol(self, name: str) -> dict[str, JsonValue]:
        """Export a symbol via context menu and return the JSON content."""
        symbol = self.get_symbol(name)
        self.ctx_menu.open_on(symbol)

        save_path = self.layout.download(
            lambda: self.ctx_menu.click_option("Export"), f"{name}_export.json"
        )

        return read_json_object(save_path)

    def drag_symbol_to_schematic(self, name: str) -> None:
        """Drag a symbol onto the schematic canvas."""
        symbol = self.get_symbol(name)
        canvas = self.page.locator(".react-flow__pane").first
        self.layout.drag(symbol, canvas)

    def add_symbol(self, symbol_type: str, *, group: str | None = None) -> str:
        """Add any symbol to the schematic and return its ID.

        This is the universal factory method for adding both built-in and custom
        symbols to the schematic canvas.

        :param symbol_type: Name of the symbol (e.g., "Button", "Valve", "My Custom
            Pump")
        :param group: Symbol group name (ignored - kept for backward compatibility).
        :returns: The data-testid of the newly created symbol node (e.g.,
            "rf__node-{uuid}")
        """
        # Creating the symbol clicks its Style tab through the hit test.
        self.notifications.close_all()
        before = self._node_ids()

        self._add_by_search(symbol_type)

        self.page.wait_for_function(
            "document.querySelectorAll('[data-testid^=\"rf__node-\"]').length > "
            f"{len(before)}"
        )

        added = [i for i in self._node_ids() if i not in before]
        if len(added) != 1:
            raise RuntimeError(f"Adding {symbol_type} added {len(added)} nodes")
        return added[0]

    def _node_ids(self) -> list[str]:
        """The data-testid of each node on the schematic canvas."""
        ids: list[str] = self.page.evaluate(
            "() => Array.from("
            "document.querySelectorAll('[data-testid^=\"rf__node-\"]'), "
            "(e) => e.getAttribute('data-testid'))"
        )
        return ids

    def _add_by_search(self, symbol_type: str) -> None:
        """Add a symbol using the search UI."""
        self.layout.show_visualization_toolbar()
        self._select_symbols_tab()
        self.layout.wait_for_visible(self.toolbar)

        self.search.wait_for(state="visible", timeout=5000)
        self.search.fill(symbol_type)

        # The toolbar header also shows the name of the selected symbol.
        item = self.toolbar.locator(".console-schematic-symbols__button").filter(
            has=self.page.locator("small").get_by_text(symbol_type, exact=True)
        )
        item.first.wait_for(state="visible", timeout=5000)
        click_past(item.first)
