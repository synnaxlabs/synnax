#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Symbol Editor modal client for creating and editing custom symbols."""

import re

from playwright.sync_api import Locator, TimeoutError as PlaywrightTimeoutError

from console import color
from console.layout import LayoutClient


class SymbolEditor:
    """Client for interacting with the Symbol Editor modal."""

    def __init__(self, layout: LayoutClient):
        self.page = layout.page
        self.layout = layout

    @property
    def modal(self) -> Locator:
        """Get the symbol editor modal locator."""
        return self.page.locator(".console-symbol-editor")

    @property
    def drop_zone(self) -> Locator:
        """Get the SVG drop zone locator."""
        return self.page.get_by_text(
            "Drop an SVG file here, or choose one from your computer."
        )

    def wait_for_open(self) -> None:
        """Wait for the editor modal to open."""
        try:
            self.drop_zone.wait_for(state="visible", timeout=3000)
        except PlaywrightTimeoutError:
            self.wait_for_form_visible()

    def wait_for_form_visible(self) -> None:
        """Wait for the form fields to appear (after SVG upload)."""
        self.page.locator("input[placeholder='Symbol name']").wait_for(
            state="visible", timeout=5000
        )

    def wait_for_closed(self) -> None:
        """Wait for the editor modal to close."""
        self.modal.wait_for(state="hidden", timeout=5000)

    def set_name(self, name: str) -> None:
        """Set the symbol name."""
        name_input = self.page.locator("input[placeholder='Symbol name']")
        name_input.fill(name)

    def upload_svg(self, svg_path: str) -> None:
        """Upload SVG file by directly calling the component's content handler.

        This must be called before setting the name or other properties,
        as the form only appears after an SVG is uploaded.

        :param svg_path: Path to the SVG file to upload.
        """
        import os

        with open(svg_path, encoding="utf-8") as f:
            svg_content = f.read()

        filename = os.path.basename(svg_path)
        name_without_ext = os.path.splitext(filename)[0]
        proper_name = " ".join(
            word.capitalize()
            for word in name_without_ext.replace("_", " ").replace("-", " ").split()
        )

        # SY-3670
        self.page.evaluate(
            """([svgContent, properName]) => {
                // Access React fiber to call FileDrop's onContentsChange prop directly
                const dropZone = document.querySelector('.console-file-drop');
                if (!dropZone) throw new Error('Drop zone not found');

                const fiberKey = Object.keys(dropZone).find(
                    k => k.startsWith('__reactFiber$'),
                );
                if (!fiberKey) throw new Error('React fiber not found');

                let fiber = dropZone[fiberKey];
                let onContentsChange = null;

                while (fiber) {
                    if (fiber.memoizedProps?.onContentsChange) {
                        onContentsChange = fiber.memoizedProps.onContentsChange;
                        break;
                    }
                    fiber = fiber.return;
                }

                if (!onContentsChange) throw new Error('onContentsChange not found');
                onContentsChange(svgContent, properName);
            }""",
            [svg_content, proper_name],
        )
        self.wait_for_form_visible()

    def _show_tab(self, name: str) -> None:
        """Show the tab of the lists with the name, "Drawing" or "Data"."""
        self.modal.get_by_role("tab", name=name, exact=True).click()

    def _part_rows(self) -> Locator:
        """Locate the parts in the part tree, without the whole drawing and without the
        shapes under an open part.
        """
        self._show_tab("Drawing")
        return self.modal.get_by_role("treeitem", level=1).filter(
            has_not_text="Whole drawing"
        )

    def part_count(self) -> int:
        """Return the number of parts."""
        return self._part_rows().count()

    def part_rows_fit(self) -> bool:
        """Return whether every part item fits its width without overflowing."""
        return bool(
            self._part_rows().evaluate_all(
                "(rows) => rows.every((row) => row.scrollWidth <= row.clientWidth)"
            )
        )

    def _paint(self, label: str, part_index: int) -> Locator:
        """Select a part and locate its paint button in the inspector, "Fill" or
        "Stroke".
        """
        self._part_rows().nth(part_index).click()
        self._inspector.get_by_placeholder("Part name").wait_for(
            state="visible", timeout=5000
        )
        return self._inspector.get_by_role("button", name=label, exact=True)

    def _pick_paint_kind(self, paint: Locator, kind: str) -> Locator:
        """Open the dialog of a paint button, pick a kind, and return the dialog."""
        paint.click()
        dialog = self.page.locator(".console-symbol-editor__paint-dialog")
        dialog.wait_for(state="visible", timeout=2000)
        dialog.get_by_role("menuitem", name=kind, exact=True).click()
        return dialog

    def _close_paint(self, dialog: Locator) -> None:
        self.page.keyboard.press("Escape")
        dialog.wait_for(state="hidden", timeout=2000)

    def _set_paint_color(self, paint: Locator, hex_color: str) -> None:
        dialog = self._pick_paint_kind(paint, "Color")
        picker = dialog.locator(".lyra-color-picker")
        picker.wait_for(state="visible", timeout=2000)
        color.enter(self.page, picker, hex_color=hex_color)
        self._close_paint(dialog)

    def set_part_stroke_color(self, hex_color: str, *, part_index: int = 0) -> None:
        """Set the stroke color for a part.

        :param hex_color: Hex color string (e.g., "#FF0000" or "FF0000").
        :param part_index: Index of the part (0-based).
        """
        self._set_paint_color(self._paint("Stroke", part_index), hex_color)

    def set_part_fill_color(self, hex_color: str, *, part_index: int = 0) -> None:
        """Set the fill color for a part.

        :param hex_color: Hex color string (e.g., "#FF0000" or "FF0000").
        :param part_index: Index of the part (0-based).
        """
        self._set_paint_color(self._paint("Fill", part_index), hex_color)

    def clear_part_fill_color(self, *, part_index: int = 0) -> None:
        """Set the fill of a part back to Drawing, so the SVG's own fill paints.

        :param part_index: Index of the part (0-based).
        """
        self._close_paint(
            self._pick_paint_kind(self._paint("Fill", part_index), "Drawing")
        )

    def get_part_fill_button_color(self, *, part_index: int = 0) -> str:
        """Return the color the swatch of a part's fill button shows, e.g. "#ff0000",
        or an empty string when the button shows an icon.

        :param part_index: Index of the part (0-based).
        """
        swatch = self._paint("Fill", part_index).locator(
            ".console-symbol-editor__swatch"
        )
        if swatch.count() == 0:
            return ""
        return str(
            swatch.evaluate(
                """(el) => '#' + getComputedStyle(el).backgroundColor
                    .match(/\\d+/g)
                    .slice(0, 3)
                    .map((v) => Number(v).toString(16).padStart(2, '0'))
                    .join('')"""
            )
        )

    def get_preview_fill(self, selector: str) -> str:
        """Return the computed fill (e.g. "rgb(255, 0, 0)") of a rendered preview shape.

        :param selector: A CSS selector resolved within the rendered preview SVG.
        """
        el = self.page.locator(f".console-preview svg {selector}").first
        el.wait_for(state="attached", timeout=5000)
        return str(el.evaluate("(el) => getComputedStyle(el).fill"))

    def assert_preview_fill(
        self, selector: str, expected_rgb: str, *, timeout: int = 5000
    ) -> None:
        """Wait until a rendered preview shape resolves to the expected computed fill.

        :param selector: A CSS selector resolved within the rendered preview SVG.
        :param expected_rgb: The expected computed fill, e.g. "rgb(255, 0, 0)".
        """
        self.page.wait_for_function(
            """([sel, exp]) => {
                const el = document.querySelector('.console-preview svg ' + sel);
                return el != null && getComputedStyle(el).fill === exp;
            }""",
            arg=[selector, expected_rgb],
            timeout=timeout,
        )

    def assert_preview_width(self, expected: float, *, timeout: int = 5000) -> None:
        """Wait until the rendered preview SVG reaches the expected width attribute."""
        self.page.wait_for_function(
            """(exp) => {
                const svg = document.querySelector('.console-preview svg');
                if (svg == null) return false;
                return Math.abs(parseFloat(svg.getAttribute('width')) - exp) < 0.5;
            }""",
            arg=expected,
            timeout=timeout,
        )

    def add_handle(self) -> None:
        """Add a new connection handle."""
        self._add_item("handle")

    def set_default_scale(self, scale_percent: int) -> None:
        """Set the default scale percentage for the symbol.

        :param scale_percent: Scale percentage (e.g., 100 for 100%, 150 for 150%). Valid
            range is 5 to 1001.
        """
        # The inspector shows the scale only while the whole drawing is selected.
        self._select_whole_drawing()
        scale_input = self._inspector.get_by_label("Scale", exact=True)
        scale_input.click(click_count=3)
        scale_input.fill(str(scale_percent))
        self.page.keyboard.press("Enter")

    @property
    def _inspector(self) -> Locator:
        return self.modal.locator(".console-symbol-editor__inspector")

    def _select_whole_drawing(self) -> None:
        """Select the whole drawing in the part tree, so the inspector edits it."""
        self._show_tab("Drawing")
        self.modal.get_by_role("treeitem", name="Whole drawing", exact=True).click()
        self._inspector.get_by_placeholder("Symbol name").wait_for(
            state="visible", timeout=5000
        )

    def _add_item(self, noun: str, name: str | None = None) -> None:
        """Click the add button of the list of the noun, such as "state", and name the
        new item when the list names its items.
        """
        self._show_tab("Drawing" if noun in ("part", "handle") else "Data")
        self.modal.get_by_role("tabpanel").get_by_role(
            "button", name=f"Add {noun}", exact=True
        ).click()
        if name is None:
            return
        editable = self.modal.locator(self.layout.EDITABLE_SELECTOR)
        editable.wait_for(state="visible", timeout=5000)
        editable.fill(name)
        self.page.keyboard.press("Enter")
        self.layout.wait_for_hidden(editable)

    def add_command(self, name: str, *, state: str, value: str) -> None:
        """Add a command that sends a fixed value on a state.

        :param name: Name of the command, such as "On".
        :param state: Name of the state that the command changes, such as "State",
            which a new symbol has.
        :param value: Name of the value that the command sends, such as "Active". A
            state with no enumeration names 0 "Base" and 1 "Active".
        """
        self._add_item("command", name)
        self.modal.get_by_role("tabpanel").get_by_role("option").filter(
            has=self.page.get_by_text(name, exact=True)
        ).click()
        self._inspector.get_by_role("heading", name=name, exact=True).wait_for(
            state="visible", timeout=5000
        )
        self._inspector.get_by_role("button", name=re.compile(r"^State")).click()
        self.layout.select_from_dropdown(state, exact=True)
        self._inspector.get_by_role("button", name=re.compile(r"^Fixed value")).click()
        self.layout.select_from_dropdown(value, exact=True)

    def add_toggle_click(self) -> None:
        """Make a click on the whole drawing toggle between the first command and the
        other command on its state.
        """
        self._select_whole_drawing()
        self._inspector.get_by_role("button", name="Toggle", exact=True).click()

    def save(self) -> None:
        """Click Save/Create button to save the symbol."""
        save_btn = self.page.get_by_role("button", name="Create", exact=True)
        if save_btn.count() == 0:
            save_btn = self.page.get_by_role("button", name="Save", exact=True)
        save_btn.dispatch_event("click")
        self.wait_for_closed()
