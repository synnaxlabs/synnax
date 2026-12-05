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
        """Get the symbols toolbar locator."""
        return self.page.locator(".console-schematic__symbols")

    @property
    def group_list(self) -> Locator:
        """Get the group list container locator."""
        return self.page.locator(".console-schematic__symbols-group-list")

    def show(self) -> None:
        """Show the visualization toolbar with symbol search."""
        self.layout.show_visualization_toolbar()

    def _select_symbols_tab(self) -> None:
        """Select the Symbols tab."""
        tab = self.page.get_by_text("Symbols", exact=True).first
        tab.wait_for(state="visible", timeout=5000)
        click_past(tab)

    def _group_tab(self, name: str) -> Locator:
        """A symbol group's tab in the group list."""
        return self.group_list.locator("[role='tab']").filter(has_text=name)

    def select_group(self, name: str) -> None:
        """Select a symbol group by name."""
        self.show()
        # Callers click the toolbar next through the hit test.
        self.notifications.close_all()
        self._select_symbols_tab()
        self.layout.wait_for_visible(self.group_list)

        group_btn = self._group_tab(name)
        self.layout.wait_for_visible(group_btn)
        click_past(group_btn)

    def create_group(self, name: str) -> None:
        """Create a new symbol group via the toolbar button."""
        self.show()
        create_group_btn = self.toolbar.get_by_role(
            "button", name="Create symbol group", exact=True
        ).first
        create_group_btn.wait_for(state="visible", timeout=5000)
        click_past(create_group_btn)

        name_input = self.layout.locator("input[placeholder='Name']")
        self.layout.wait_for_visible(name_input)
        name_input.fill(name)

        self.layout.click_btn("Save")
        self.layout.wait_for_hidden(name_input)

        self.show()
        group_btn = self._group_tab(name)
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

        group_btn = self._group_tab(old_name)
        self._rename_inline(group_btn, new_name)

        renamed_btn = self._group_tab(new_name)
        self.layout.wait_for_visible(renamed_btn)

    def delete_group(self, name: str) -> None:
        """Delete a symbol group via context menu."""
        self.show()
        group_btn = self._group_tab(name)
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
            group_btn = self._group_tab(name)
            self.layout.wait_for_visible(group_btn)
            return True
        except PlaywrightTimeoutError:
            return False

    def wait_for_group_removed(self, name: str) -> None:
        """Wait for a symbol group to be hidden/removed."""
        group_btn = self._group_tab(name)
        self.layout.wait_for_hidden(group_btn)

    def create_symbol(self) -> SymbolEditor:
        """Open the symbol editor to create a new symbol."""
        # The empty symbol list shows an action of the same name.
        create_symbol_btn = self.group_list.get_by_role(
            "button", name="Create symbol", exact=True
        ).first
        create_symbol_btn.click()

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
        """Wait for a symbol to be hidden/removed."""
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
        """Import a symbol envelope into the selected group via the toolbar.

        Only drives the file chooser; callers assert the outcome via
        ``symbol_exists`` or the notifications client. Requires a remote
        (user-created) group to be selected: the button is disabled otherwise.

        :param path: Path to the symbol JSON file to import.
        """
        button = self.toolbar.get_by_role("button", name="Import symbol", exact=True)
        with self.page.expect_file_chooser() as fc_info:
            button.click()
        fc_info.value.set_files(path)

    def import_group(self, zip_path: str) -> None:
        """Import a symbol group bundle zip through the import-group modal.

        Only drives the modal and file chooser; callers assert the outcome via
        ``group_exists`` or the notifications client.

        :param zip_path: Path to the bundle zip to import.
        """
        button = self.toolbar.get_by_role(
            "button", name="Import symbol group", exact=True
        )
        button.wait_for(state="visible", timeout=5000)
        button.dispatch_event("click")
        zone = self.layout.dialog.get_by_text("Drop a .zip or folder here")
        self.layout.wait_for_visible(zone)
        with self.page.expect_file_chooser() as fc_info:
            zone.click()
        fc_info.value.set_files(zip_path)

    def export_group(self, name: str) -> str:
        """Export a symbol group via context menu and return the saved zip path."""
        self.show()
        group_btn = self._group_tab(name)
        self.layout.wait_for_visible(group_btn)
        self.ctx_menu.open_on(group_btn)
        with self.page.expect_download(timeout=10000) as download_info:
            self.ctx_menu.click_option("Export")
        zip_path = str(self.layout.results_dir / f"{name}_export.zip")
        download_info.value.save_as(zip_path)
        return zip_path

    def export_symbol(self, name: str) -> dict[str, JsonValue]:
        """Export a symbol via context menu and return the JSON content."""
        symbol = self.get_symbol(name)
        self.ctx_menu.open_on(symbol)

        with self.page.expect_download(timeout=5000) as download_info:
            self.ctx_menu.click_option("Export")

        download = download_info.value
        save_path = str(self.layout.results_dir / f"{name}_export.json")
        download.save_as(save_path)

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

        search_input = self.toolbar.locator("input[role='textbox']").first
        search_input.wait_for(state="attached", timeout=5000)
        search_input.fill(symbol_type)

        # The toolbar header also shows the name of the selected symbol.
        item = self.toolbar.locator(".console-schematic-symbols__button").filter(
            has=self.page.locator("small").get_by_text(symbol_type, exact=True)
        )
        item.first.wait_for(state="visible", timeout=5000)
        click_past(item.first)
