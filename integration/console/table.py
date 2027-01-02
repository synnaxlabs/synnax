#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re

from playwright.sync_api import Locator, expect

import synnax as sy
from console.channels import ChannelClient
from console.layout import LayoutClient
from console.multiedit import Colors
from console.notifications import click_past
from console.page import ConsolePage, PageType

_DATA_ROW_SELECTOR = ".pluto-table__row:not(.pluto-table__col-resizer)"


class Table(ConsolePage):
    """Table page management interface"""

    page_type: PageType = "table"
    pluto_label: str = ".pluto-table"

    def __init__(
        self,
        *,
        layout: LayoutClient,
        client: sy.Synnax,
        page_name: str,
        pane_locator: Locator,
    ) -> None:
        """Initialize a Table page wrapper (see ConsolePage.__init__ for details)."""
        super().__init__(
            layout=layout, client=client, page_name=page_name, pane_locator=pane_locator
        )
        self.colors = Colors(self.page)

    def set_cell_channel(
        self, channel_name: str, *, row: int = 0, col: int = 0
    ) -> None:
        """Set a cell to display a channel's telemetry value.

        :param channel_name: Name of the channel to display
        :param row: Row index (0-based)
        :param col: Column index (0-based)
        """
        self._get_cell(row, col).click()
        self.set_toolbar_variant("Readout")
        self.page.get_by_role("tab", name="Telemetry", exact=True).click()
        self.layout.click_btn("Channel")
        self.layout.select_from_dropdown(channel_name)

    def set_cell_control(
        self, variant: str, *, command: str, state: str, row: int = 0, col: int = 0
    ) -> None:
        """Set a cell to a control that commands one channel and shows another.

        :param variant: The type of the control, such as "Switch"
        :param command: Name of the channel that the control writes
        :param state: Name of the channel that reports the state
        :param row: Row index (0-based)
        :param col: Column index (0-based)
        """
        self._select_cell(row, col)
        self.set_toolbar_variant(variant)
        self.page.get_by_role("tab", name="Control", exact=True).click()
        for section, name in (("Command", command), ("State", state)):
            button = self.layout.form_section(section).locator("button").first
            button.click()
            self.layout.select_from_dropdown(name)
            expect(button).to_contain_text(name)

    def get_cell_switch(self, *, row: int = 0, col: int = 0) -> Locator:
        """Get the switch of a switch cell."""
        return self._get_cell(row, col).get_by_role("checkbox")

    def choose_command(self, name: str) -> None:
        """Pick a command from the menu that a switch with no known state opens."""
        commands = self.page.get_by_role("dialog", name="Commands")
        commands.get_by_role("menuitem", name=name, exact=True).click()

    def get_own_control_icon(self, *, row: int = 0, col: int = 0) -> Locator:
        """Get the icon of a cell that this Console has control of. A click returns
        control.
        """
        return self._get_cell(row, col).get_by_role(
            "button", name=re.compile("^You have control")
        )

    def get_cell_channel(self, row: int = 0, col: int = 0) -> str:
        """Get the channel name displayed in a cell.

        :param row: Row index (0-based)
        :param col: Column index (0-based)
        :returns: The channel name or empty string if not set
        """
        self._select_cell(row, col)
        self.page.get_by_role("tab", name="Telemetry", exact=True).click()
        channel_btn = (
            self.page.locator('text="Channel"').locator("..").locator("button").first
        )
        return channel_btn.inner_text().strip()

    def get_cell_text(self, row: int = 0, col: int = 0) -> str:
        """Get the text content of a text cell.

        :param row: Row index (0-based)
        :param col: Column index (0-based)
        :returns: The text value of the cell
        """
        self._open_style(row, col)
        text_input = self.page.locator("text=Text").locator("..").locator("input").first
        return text_input.input_value().strip()

    def has_text(self, text: str, *, row: int = 0, col: int = 0) -> bool:
        """Check if a text cell contains the given text.

        :param text: Text to check for
        :param row: Row index (0-based)
        :param col: Column index (0-based)
        :returns: True if the cell text matches
        """
        return self.get_cell_text(row, col) == text

    def has_channel(self, channel_name: str, *, row: int = 0, col: int = 0) -> bool:
        """Check if a channel is shown in a cell.

        :param channel_name: Name of the channel to check
        :param row: Row index (0-based)
        :param col: Column index (0-based)
        :returns: True if the channel is displayed in the cell
        """
        return channel_name in self.get_cell_channel(row, col)

    def add_row(self) -> None:
        """Add a new row to the table by clicking the add-row button."""
        button = self.page.get_by_role("button", name=re.compile(r"^Add \d+ rows?$"))
        button.wait_for(state="visible", timeout=5000)
        button.click()

    def add_column(self) -> None:
        """Add a new column to the table by clicking the add-column button."""
        button = self.page.get_by_role("button", name=re.compile(r"^Add \d+ columns?$"))
        button.wait_for(state="visible", timeout=5000)
        button.click()

    def delete_row(self, row: int, *, col: int = 0) -> None:
        """Delete a row via context menu on a cell.

        :param row: Row index (0-based)
        :param col: Column index (0-based) of the cell to right-click
        """
        cell = self._get_cell(row, col)
        self.ctx_menu.action(cell, f"Delete row {row + 1}")

    def delete_column(self, col: int, *, row: int = 0) -> None:
        """Delete a column via context menu on a cell.

        :param col: Column index (0-based) of the column to delete
        :param row: Row index (0-based) of the cell to right-click
        """
        cell = self._get_cell(row, col)
        letter = chr(ord("A") + col)
        self.ctx_menu.action(cell, f"Delete column {letter}")

    def add_redline_band(self, row: int, col: int, threshold: float) -> None:
        """Add a threshold band to the redline of a readout cell.

        The cell must already be set to "Readout" variant with a channel configured.

        :param row: Row index (0-based)
        :param col: Column index (0-based)
        :param threshold: Lowest value the band paints. It must exceed every existing
            threshold, since a new band is added at the bottom of the list.
        """
        bands = self._open_redline_bands(row, col)
        self.page.locator(".pluto-redline-form").get_by_text(
            "Add band", exact=True
        ).click()
        threshold_input = bands.locator(".lyra-list__item input").last
        threshold_input.fill(str(threshold))
        threshold_input.press("Enter")

    def get_redline_thresholds(self, row: int, col: int) -> list[str]:
        """Get the band thresholds of a readout cell's redline, lowest first.

        :param row: Row index (0-based)
        :param col: Column index (0-based)
        :returns: The threshold of each band as shown in its input
        """
        inputs = self._open_redline_bands(row, col).locator(".lyra-list__item input")
        return [inputs.nth(i).input_value() for i in range(inputs.count())]

    def show_sparkline(self, row: int, col: int) -> None:
        """Show the sparkline of a readout cell.

        :param row: Row index (0-based)
        :param col: Column index (0-based)
        """
        self._open_style(row, col)
        toggle = self.page.get_by_label("Visible", exact=True)
        if not toggle.is_checked():
            toggle.click()

    def align(self, row: int, col: int, *places: str) -> None:
        """Align the content of a cell.

        :param row: Row index (0-based)
        :param col: Column index (0-based)
        :param places: The name of each side to pick, such as "Right" or "Bottom"
        """
        self._open_style(row, col)
        for place in places:
            self.page.get_by_role("button", name=place, exact=True).click()

    def expect_aligned(self, row: int, col: int, *places: str) -> None:
        """Wait until the form of a cell shows each side as picked."""
        self._open_style(row, col)
        for place in places:
            button = self.page.get_by_role("button", name=place, exact=True)
            expect(button).to_have_class(re.compile(r"lyra--selected"))

    def _open_style(self, row: int, col: int) -> None:
        """Open the style tab of a cell."""
        self._select_cell(row, col)
        self.open_style()

    def _open_redline_bands(self, row: int, col: int) -> Locator:
        """Open the redline tab of a cell and return its band list."""
        self._select_cell(row, col)
        self.page.get_by_role("tab", name="Redline", exact=True).click()
        bands = self.page.locator(".pluto-redline-form__bands")
        bands.wait_for(state="visible", timeout=5000)
        return bands

    def _select_cell(self, row: int, col: int) -> None:
        """Focus the tab, click a cell, and open the visualization toolbar."""
        self.layout.get_tab(self.page_name).click()
        self._get_cell(row, col).click()
        self.layout.show_visualization_toolbar()

    def _get_cell(self, row: int, col: int) -> Locator:
        """Get a locator for a specific cell in the table.

        :param row: Row index (0-based)
        :param col: Column index (0-based)
        :returns: Locator for the cell element
        """
        cells = self.page.locator(".pluto-table__cell")
        cell_index = row * self.get_column_count() + col
        return cells.nth(cell_index)

    def expect_fill(self, row: int, col: int, rgb: tuple[int, int, int]) -> None:
        """Wait until the cell paints its fill in the given color."""
        r, g, b = rgb
        expect(self._get_cell(row, col)).to_have_css(
            "background-color", f"rgb({r}, {g}, {b})"
        )

    def _get_indicator(self, direction: str, index: int) -> Locator:
        """Get a locator for the indicator of the row ("y") or column ("x") at index."""
        return self.page.locator(f'td[id^="resizer-{direction}-"]').nth(index)

    def get_row_count(self) -> int:
        """Get the number of data rows in the table (excludes the column resizer
        row).
        """
        self.page.locator(_DATA_ROW_SELECTOR).first.wait_for(
            state="visible", timeout=5000
        )
        return self.page.locator(_DATA_ROW_SELECTOR).count()

    def get_column_count(self) -> int:
        """Get the number of data columns in the table (excludes the row resizer
        cell).
        """
        data_row = self.page.locator(_DATA_ROW_SELECTOR).first
        data_row.wait_for(state="visible", timeout=5000)
        return data_row.locator(".pluto-table__cell").count()

    def select_cell(self, row: int, col: int) -> None:
        """Single-click select a cell."""
        self._get_cell(row, col).click()

    def shift_select_cell(self, row: int, col: int) -> None:
        """Shift-click to extend the selection through this cell."""
        self._get_cell(row, col).click(modifiers=["Shift"])

    def ctrl_select_cell(self, row: int, col: int) -> None:
        """Ctrl/Cmd-click to toggle this cell in the selection."""
        self._get_cell(row, col).click(modifiers=["ControlOrMeta"])

    def select_row_via_header(self, row: int) -> None:
        """Click the row indicator (left header) to select every cell in the row."""
        self._get_indicator("y", row).click()

    def select_col_via_header(self, col: int) -> None:
        """Click the column indicator (top header) to select every cell in the
        column.
        """
        self._get_indicator("x", col).click()

    def add_row_above(self, row: int, *, col: int = 0) -> None:
        """Insert a row above the row containing the cell at (row, col)."""
        self.ctx_menu.action(self._get_cell(row, col), "Add row above")

    def add_row_below(self, row: int, *, col: int = 0) -> None:
        """Insert a row below the row containing the cell at (row, col)."""
        self.ctx_menu.action(self._get_cell(row, col), "Add row below")

    def add_col_left(self, col: int, *, row: int = 0) -> None:
        """Insert a column to the left of the cell at (row, col)."""
        self.ctx_menu.action(self._get_cell(row, col), "Add column left")

    def add_col_right(self, col: int, *, row: int = 0) -> None:
        """Insert a column to the right of the cell at (row, col)."""
        self.ctx_menu.action(self._get_cell(row, col), "Add column right")

    def set_cell_text(self, row: int, col: int, text: str) -> None:
        """Replace the text content of a text-variant cell."""
        self.start_cell_text(row, col, text)
        self.page.keyboard.press("Enter")

    def start_cell_text(self, row: int, col: int, text: str) -> None:
        """Type over the text of a text-variant cell and leave the cell in edit."""
        self._get_cell(row, col).dblclick()
        self.page.keyboard.type(text)

    def expect_cell_text(self, row: int, col: int, text: str) -> None:
        """Wait until the text cell shows the text, without a click on the cell."""
        expect(self._get_cell(row, col)).to_have_text(text)

    def copy(self) -> None:
        """Cmd/Ctrl + C — copy current selection to clipboard."""
        self.layout.press_key("ControlOrMeta+c")

    def paste(self) -> None:
        """Cmd/Ctrl + V — paste clipboard at current selection anchor."""
        self.layout.press_key("ControlOrMeta+v")

    def delete_selected(self) -> None:
        """Delete key — clear selected cells, removing fully-selected rows/cols."""
        self.layout.press_key("Delete")

    def undo(self) -> None:
        """Cmd/Ctrl + Z — pop the last entry off the undo stack."""
        self.layout.press_key("ControlOrMeta+z")

    def redo(self) -> None:
        """Cmd/Ctrl + Shift + Z — re-apply the most recently undone entry."""
        self.layout.press_key("ControlOrMeta+Shift+z")

    def toggle_editing(self) -> None:
        """Toggle the editable state via the cell context menu."""
        cell = self._get_cell(0, 0)
        self.ctx_menu.open_on(cell)
        label = (
            "Disable editing"
            if self.ctx_menu.has_option("Disable editing")
            else "Enable editing"
        )
        self.ctx_menu.click_option(label)

    def show_indicators(self) -> None:
        """Show the row and column indicators while editing is off."""
        self.ctx_menu.action(self._get_cell(0, 0), "Show indicators")
        self.expect_indicators(visible=True)

    def expect_indicators(self, *, visible: bool) -> None:
        """Wait until the row and column indicators show or hide."""
        for direction in ("x", "y"):
            expect(self._get_indicator(direction, 0)).to_be_visible(visible=visible)

    def _drag_by(self, handle: Locator, dx: float, dy: float, name: str) -> None:
        """Press the center of handle, move the pointer by (dx, dy), and release."""
        box = handle.bounding_box()
        if box is None:
            raise ValueError(f"Could not locate {name}")
        cx = box["x"] + box["width"] / 2
        cy = box["y"] + box["height"] / 2
        self.page.mouse.move(cx, cy)
        self.page.mouse.down()
        self.page.mouse.move(cx + dx, cy + dy, steps=10)
        self.page.mouse.up()

    def drag_col_resizer(self, col: int, dx: float) -> None:
        """Drag the right edge of a column's resize handle by `dx` pixels.

        Positive `dx` widens the column; negative narrows it.
        """
        handle = self._get_indicator("x", col).locator("button")
        self._drag_by(handle, dx, 0, f"resize handle for column {col}")

    def drag_row_resizer(self, row: int, dy: float) -> None:
        """Drag the bottom edge of a row's resize handle by `dy` pixels."""
        handle = self._get_indicator("y", row).locator("button")
        self._drag_by(handle, 0, dy, f"resize handle for row {row}")

    def drag_col_label(self, col: int, dx: float) -> None:
        """Drag a column's indicator label by `dx` pixels to move the column."""
        label = self._get_indicator("x", col).locator(".pluto-table__label")
        self._drag_by(label, dx, 0, f"label for column {col}")

    def drag_row_label(self, row: int, dy: float) -> None:
        """Drag a row's indicator label by `dy` pixels to move the row."""
        label = self._get_indicator("y", row).locator(".pluto-table__label")
        self._drag_by(label, 0, dy, f"label for row {row}")

    def drag_fill_handle(self, row: int, col: int) -> None:
        """Drag the handle at the corner of the selected block onto a cell."""
        handle = self.page.locator(".pluto-table-frame__fill-handle")
        start = handle.bounding_box()
        end = self._get_cell(row, col).bounding_box()
        if start is None or end is None:
            raise ValueError(f"Could not locate the fill handle or cell ({row}, {col})")
        dx = end["x"] + end["width"] / 2 - start["x"] - start["width"] / 2
        dy = end["y"] + end["height"] / 2 - start["y"] - start["height"] / 2
        self._drag_by(handle, dx, dy, "fill handle")

    def get_cell_key(self, row: int, col: int) -> str:
        """Read the key of the cell at (row, col)."""
        key = self._get_cell(row, col).get_attribute("id")
        if key is None:
            raise ValueError(f"Cell ({row}, {col}) has no key")
        return key

    def wait_for_cell_key(self, row: int, col: int, *, key: str) -> None:
        """Wait until the cell with the given key sits at (row, col)."""
        expect(self._get_cell(row, col)).to_have_attribute("id", key)

    def get_column_width(self, col: int) -> float:
        """Read the rendered pixel width of a column."""
        indicator = self._get_indicator("x", col)
        return float(indicator.evaluate("el => el.offsetWidth"))

    def get_row_height(self, row: int) -> float:
        """Read the rendered pixel height of a row's indicator."""
        indicator = self._get_indicator("y", row)
        return float(indicator.evaluate("el => el.offsetHeight"))

    def set_toolbar_variant(self, variant: str) -> None:
        """Change the selected cells to a type, and accept the loss of their content.

        :param variant: The name of the type on the cells tab, such as "Readout"
        """
        self.layout.show_visualization_toolbar()
        click_past(self.page.get_by_label("Change cell type", exact=True))
        click_past(self._cell_type(variant))
        chip = ".console-toolbar__change-chip"
        modal = self.layout.MODAL_SELECTOR
        # The change ends at once, or it asks first when a cell loses content.
        self.page.wait_for_function(
            "([chip, modal]) => document.querySelector(chip) == null"
            " || document.querySelector(modal) != null",
            arg=[chip, modal],
        )
        dialog = self.page.locator(modal)
        if dialog.count() > 0:
            click_past(dialog.get_by_role("button", name="Change", exact=True))
        self.layout.wait_for_hidden(self.page.locator(chip))

    def drop_cell_type(self, variant: str, *, row: int, col: int) -> None:
        """Drag a type from the cells tab onto a cell."""
        self.layout.show_visualization_toolbar()
        self.page.get_by_role("tab", name="Cells", exact=True).click()
        self._cell_type(variant).drag_to(self._get_cell(row, col))

    def drop_channel(
        self, name: str, *, channels: ChannelClient, row: int, col: int
    ) -> None:
        """Drag a channel from the sidebar onto a cell with text, and replace it."""
        channels.show_channels()
        # The channel tree is windowed, so the item must scroll into the DOM first.
        item = channels.tree.wait_for_name("channel:", name)
        self.layout.drag(item, self._get_cell(row, col))
        dialog = self.page.locator(self.layout.MODAL_SELECTOR)
        dialog.get_by_role("button", name="Replace", exact=True).click()
        self.layout.wait_for_hidden(dialog)
        channels.hide_channels()

    def _cell_type(self, variant: str) -> Locator:
        """Get a type of cell on the cells tab."""
        items = self.page.locator(".console-table__cells [draggable]")
        name = self.page.locator("small").get_by_text(variant, exact=True)
        return items.filter(has=name).last

    def copy_properties(self, row: int, col: int) -> None:
        """Copy the properties of the selection, or of a cell outside it."""
        self.ctx_menu.action(self._get_cell(row, col), "Copy properties")

    def paste_properties(self) -> None:
        """Paste every copied property onto the selected cells."""
        self.layout.press_key("ControlOrMeta+Alt+v")

    def get_toolbar_variant(self) -> str:
        """Read the cell type from the toolbar header. "Mixed" when the selected
        cells disagree on type."""
        self.layout.show_visualization_toolbar()
        return self.page.locator(".console-toolbar__change-name").inner_text().strip()

    def open_style(self) -> None:
        """Open the style tab of the selected cells."""
        self.layout.show_visualization_toolbar()
        self.page.get_by_role("tab", name="Style", exact=True).click()

    def set_text_style(self, name: str) -> None:
        """Pick a text style for the text of the selected cells."""
        self._text_style_field().click()
        dialog = self.page.get_by_role("dialog")
        dialog.get_by_role("option", name=name, exact=True).click()
        self.expect_text_style(name)

    def expect_text_style(self, name: str) -> None:
        """Expect the text style that the selected cells share, or "Mixed"."""
        expect(self._text_style_field()).to_have_accessible_name(f"Style {name}")

    def _text_style_field(self) -> Locator:
        """The field of the toolbar that picks a text style."""
        self.open_style()
        toolbar = self.layout.show_visualization_toolbar()
        return toolbar.get_by_role("button", name=re.compile("^Style "))

    def get_toolbar_cell_count(self) -> int:
        """Read the multi-cell selection count from the toolbar breadcrumb.

        Returns the N from the "N cells" segment when 2+ cells are
        selected, 1 when a single cell is selected (the segment shows a
        position like "A1"), or 0 when no cell is selected.
        """
        self.layout.show_visualization_toolbar()
        segments = self.page.locator(".lyra-breadcrumb__segment")
        if segments.count() < 2:
            return 0
        text = segments.nth(1).inner_text().strip()
        if text.endswith("cells"):
            return int(text.split()[0])
        return 1
