#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Literal, TypeVar

from playwright.sync_api import Locator, expect

import synnax as sy
from console.layout import LayoutClient
from console.multiedit import Colors
from console.notifications import click_past
from console.page import ConsolePage, PageType
from console.schematic.symbol import (
    Properties,
    Symbol,
    edit_toggle,
)
from x.control import Authority
from x.spatial import AngularDirection, OuterLocation

_SymbolT = TypeVar("_SymbolT", bound=Symbol)


SCHEMATIC_VERSION = 6

AlignmentType = Literal[
    "vertical",
    "horizontal",
    "left",
    "right",
    "top",
    "bottom",
]

DistributionType = Literal[
    "horizontal",
    "vertical",
]


class Schematic(ConsolePage):
    """Schematic page management interface"""

    page_type: PageType = "schematic"
    pluto_label: str = ".react-flow__pane"

    def __init__(
        self,
        *,
        layout: LayoutClient,
        client: sy.Synnax,
        page_name: str,
        pane_locator: Locator,
    ):
        """Initialize a Schematic page wrapper (see ConsolePage.__init__ for
        details).
        """
        super().__init__(
            layout=layout, client=client, page_name=page_name, pane_locator=pane_locator
        )
        self.colors = Colors(self.page)

    def select(self, symbols: list[Symbol]) -> None:
        """Replace the selection with `symbols` and show the Properties tab."""
        # A click on a node that is already selected keeps the rest of the selection,
        # so an empty spot of the canvas clears it first.
        if self.pane_locator is None:
            raise RuntimeError("Schematic pane locator not available")
        self.pane_locator.click(position={"x": self._empty_x(), "y": 10})
        for symbol in symbols:
            symbol.shift_click()
        self.layout.show_visualization_toolbar()
        self.page.get_by_role("tab", name="Properties", exact=True).click()

    def open_selection_tab(self, tab: str) -> None:
        """Open a tab of the properties of the selection.

        :param tab: The key of the tab, such as "arrange", "style", or "label".
        """
        # The toolbar has its own Control tab, which renders before the form's.
        locator = self.page.locator(f"[data-tab-key='{tab}']").last
        locator.wait_for(state="visible", timeout=5000)
        click_past(locator)

    def _empty_x(self) -> float:
        """The x of an empty spot at the top of the canvas, relative to its pane. In
        edit mode the layers panel covers the left of the canvas, so the spot is right
        of the panel.
        """
        if self.pane_locator is None:
            raise RuntimeError("Schematic pane locator not available")
        layers = self.pane_locator.locator(
            "xpath=ancestor::*[contains(@class, 'pluto-diagram__container')][1]"
        ).locator(".console-schematic-layers")
        pane = self.pane_locator.bounding_box()
        box = layers.bounding_box() if layers.count() > 0 else None
        if pane is None or box is None:
            return 10
        return box["x"] + box["width"] - pane["x"] + 10

    def create_symbol(self, symbol: _SymbolT) -> _SymbolT:
        """Add a symbol to the schematic and configure it.

        :param symbol: Symbol instance to add to the schematic
        :returns: The configured symbol instance

        Example:
            valve = Valve(
                label="Pressure Valve",
                state_channel="press_vlv_state",
                command_channel="press_vlv_cmd"
            )
            configured_valve = schematic.create_symbol(valve)
            configured_valve.move(delta_x=-90, delta_y=-100)
        """
        self.enable_edit()
        symbol.create(self.layout)
        return symbol

    def find_symbol(self, symbol: Symbol) -> Symbol:
        """Find an existing symbol on the schematic by label and attach it.

        Use this to get a reference to a symbol that was already created
        (e.g., when opening a schematic as a different user).

        :param symbol: Symbol instance with label set (not yet attached to schematic).
        :returns: The same symbol, now attached to the existing schematic node.
        """
        symbol.page = self.page
        symbol.layout = self.layout
        symbol.notifications = self.notifications
        symbol.locator = (
            self.page.locator(".react-flow__node")
            .filter(has=self.page.get_by_text(symbol.label, exact=True))
            .first
        )
        symbol.locator.wait_for(state="visible", timeout=5000)
        return symbol

    def get_control_legend_entries(self) -> list[str]:
        """Get list of writer names from the control legend.

        :returns: List of writer names currently shown in the legend. Returns empty list
            if legend is not visible.
        """
        legend = self.page.locator(".pluto-legend")
        if legend.count() == 0 or not legend.is_visible():
            return []

        entries = legend.locator(".pluto-legend-entry")
        return [entry.inner_text().strip() for entry in entries.all()]

    def align(
        self,
        symbols: list[Symbol],
        alignment: AlignmentType,
        *,
        tolerance: float | None = None,
    ) -> None:
        """
        Align multiple symbols using the schematic alignment controls.

        :param symbols: List of symbols to align (must have at least 2 symbols)
        :param alignment: The alignment type to apply
        :param tolerance: Maximum allowed difference in pixels for assertion. Defaults
            to 3.0 for edge alignments (left/right/top/bottom) and 15.0 for center
            alignments (horizontal/vertical).
        :raises ValueError: If fewer than 2 symbols are provided
        :raises AssertionError: If symbols are not properly aligned within tolerance
            after alignment
        """
        if len(symbols) < 2:
            raise ValueError("At least 2 symbols are required for alignment")

        alignment_labels = {
            "vertical": "Align symbols vertically",
            "horizontal": "Align symbols horizontally",
            "left": "Align symbols left",
            "right": "Align symbols right",
            "top": "Align symbols top",
            "bottom": "Align symbols bottom",
        }

        symbols[0].click()
        for symbol in symbols[1:]:
            symbol.shift_click()
        self.open_selection_tab("arrange")

        alignment_button = self.page.get_by_role(
            "button", name=alignment_labels[alignment], exact=True
        )
        alignment_button.wait_for(state="visible", timeout=2000)
        alignment_button.click()

        # Deselect all symbols
        for symbol in symbols:
            symbol.shift_click()

    def distribute(
        self,
        symbols: list[Symbol],
        distribution: DistributionType,
        *,
        tolerance: float | None = None,
    ) -> None:
        """
        Distribute multiple symbols evenly using the schematic distribution controls.

        :param symbols: List of symbols to distribute (must have at least 3 symbols)
        :param distribution: The distribution type to apply ('horizontal' or 'vertical')
        :param tolerance: Maximum allowed difference in spacing for assertion (default:
            3.0 for horizontal, 20.0 for vertical)
        :raises ValueError: If fewer than 3 symbols are provided (otherwise, nothing to
            distribute)
        :raises AssertionError: If symbols are not evenly distributed within tolerance
            after distribution
        """
        if len(symbols) < 3:
            raise ValueError("At least 3 symbols are required for distribution")

        label = (
            "Space evenly across"
            if distribution == "horizontal"
            else "Space evenly down"
        )

        symbols[0].click()
        for symbol in symbols[1:]:
            symbol.shift_click()
        self.open_selection_tab("arrange")

        distribution_button = self.page.get_by_role("button", name=label, exact=True)
        distribution_button.wait_for(state="visible", timeout=2000)
        distribution_button.click()
        for symbol in symbols:
            symbol.shift_click()

    def rotate(
        self,
        symbols: list[Symbol],
        direction: AngularDirection,
        *,
        group: bool = False,
    ) -> None:
        """
        Rotate multiple symbols using the schematic rotation controls.

        :param symbols: List of symbols to rotate (must have at least 1 symbol)
        :param direction: The rotation direction ('clockwise' or 'counterclockwise')
        :param group: If True, rotate symbols around their group center. If False,
            rotate each individually.
        :raises ValueError: If no symbols are provided
        """
        if len(symbols) < 1:
            raise ValueError("At least 1 symbol is required for rotation")

        subject = "selection" if group else "symbols"
        label = f"Rotate {subject} {direction}"

        # Select all symbols
        symbols[0].click()
        for symbol in symbols[1:]:
            symbol.shift_click()
        if len(symbols) >= 2:
            self.open_selection_tab("arrange")

        rotation_button = self.page.get_by_role("button", name=label, exact=True)
        rotation_button.wait_for(state="visible", timeout=2000)
        rotation_button.click()

        # Wait for rotation animation/processing
        self.page.wait_for_timeout(100)

        # Deselect all symbols
        for symbol in symbols:
            symbol.shift_click()

    def connect_symbols(
        self,
        *,
        source_symbol: Symbol,
        source_handle: OuterLocation,
        target_symbol: Symbol,
        target_handle: OuterLocation,
    ) -> None:
        """Connect two symbols by dragging from source handle to target handle."""
        source_x, source_y = self.find_symbol_handle(source_symbol, source_handle)
        target_x, target_y = self.find_symbol_handle(target_symbol, target_handle)

        self.page.mouse.move(source_x, source_y)
        self.page.mouse.down()
        self.page.mouse.move(target_x, target_y, steps=10)
        self.page.mouse.up()

    def find_symbol_handle(
        self, symbol: Symbol, handle: OuterLocation
    ) -> tuple[float, float]:
        """Calculate the coordinates of a symbol's connection handle."""
        symbol_box = symbol.locator.bounding_box()
        if not symbol_box:
            raise RuntimeError(f"Could not get bounding box for symbol {symbol.label}")

        x, y, w, h = (
            symbol_box["x"],
            symbol_box["y"],
            symbol_box["width"],
            symbol_box["height"],
        )

        handle_positions = {
            "left": (x, y + h / 2),
            "right": (x + w, y + h / 2),
            "top": (x + w / 2, y),
            "bottom": (x + w / 2, y + h),
        }

        if handle not in handle_positions:
            valid_handles = ", ".join(handle_positions.keys())
            raise ValueError(
                f"Invalid handle: {handle}. Must be one of: {valid_handles}"
            )

        return handle_positions[handle]

    def select_edge(
        self,
        *,
        source_symbol: Symbol,
        source_handle: OuterLocation,
        target_symbol: Symbol,
        target_handle: OuterLocation,
    ) -> None:
        """Select the edge between two symbol handles by clicking its midpoint.

        The orthogonal edge routed between two handles passes through the midpoint
        of their coordinates. The press zone of an edge is 18 px wide, so a click at
        that midpoint selects the edge when the route passes within 9 px of it.
        """
        source_x, source_y = self.find_symbol_handle(source_symbol, source_handle)
        target_x, target_y = self.find_symbol_handle(target_symbol, target_handle)
        self.page.mouse.click((source_x + target_x) / 2, (source_y + target_y) / 2)

    def get_edge_variant(self) -> str:
        """Get the variant of the currently selected edge from the properties panel.

        An edge must be selected first (see select_edge).
        """
        return self.layout.get_dropdown_value("Type")

    def set_edge_variant(self, variant: str) -> None:
        """Set the variant of the currently selected edge via the properties panel.

        An edge must be selected first (see select_edge).

        :param variant: The display name of the edge variant (e.g. "Electric signal").
        """
        self.layout.show_visualization_toolbar()
        self.page.get_by_text("Properties", exact=True).first.click()
        self.layout.click_btn("Type")
        self.layout.select_from_dropdown(variant, exact=True)

    def get_edge_count(self) -> int:
        """Get the number of edges on the schematic pane."""
        return self.page.locator(".react-flow__edge").count()

    @property
    def symbol_name(self) -> Locator:
        """The toolbar header name of the selected symbols, or Mixed when they differ.

        Symbols must be selected first (see select).
        """
        return self.page.locator(".console-schematic__symbol-name")

    def change_symbol(self, name: str) -> None:
        """Change the selected symbols to the named symbol from the symbols tab.

        Symbols must be selected first (see select). A click on the symbols tab
        ends the change, so this searches the tab that the change opens.

        :param name: The name of the symbol in the symbols tab (e.g. "Solenoid").
        """
        click_past(self.page.get_by_label("Change symbol", exact=True))
        symbols = self.page.locator(".console-schematic__symbols")
        self.layout.wait_for_visible(symbols)
        symbols.locator("input[role='textbox']").first.fill(name)
        item = symbols.locator(".console-schematic-symbols__button").filter(
            has=self.page.locator("small").get_by_text(name, exact=True)
        )
        click_past(item.first)
        self.layout.wait_for_hidden(self.page.locator(".console-schematic__change"))

    def set_authority(self, authority: int) -> None:
        """Set the control authority for the schematic page."""
        if authority > 255 or authority < 0:
            raise ValueError(
                f"Control Authority must be between 0 and 255, got {authority}"
            )
        click_past(self.page.get_by_text("Control", exact=True).first)
        self.layout.fill_input_field("Control Authority", str(authority))

    def set_properties(
        self,
        *,
        control_authority: int | None = None,
        show_control_legend: bool | None = None,
    ) -> None:
        """Set schematic properties."""
        click_past(self.page.get_by_text("Control", exact=True).first)

        if control_authority is not None:
            if control_authority < 0 or control_authority > 255:
                raise ValueError(
                    "Control Authority must be between 0 and 255, got "
                    f"{control_authority}"
                )
            self.layout.fill_input_field("Control Authority", str(control_authority))
            self.page.keyboard.press("Enter")

        if show_control_legend is not None:
            legend_toggle = (
                self.page.locator("text=Show control state legend")
                .locator("..")
                .locator("input[type='checkbox']")
            )
            if legend_toggle.count() > 0:
                current_state = legend_toggle.is_checked()
                if current_state != show_control_legend:
                    click_past(legend_toggle)

    # The control and edit toggles name themselves by the action they offer, so
    # the visible label doubles as the state: a "Release control" button means
    # control is acquired, a "Disable editing" button means editing is on.

    def has_control_toggle(self) -> bool:
        """Report whether the control acquisition toggle is offered.

        The toggle is gated on framer create, so a user without it never sees one.

        :returns: True when the toggle is present in either state.
        """
        acquire = self.page.get_by_role("button", name="Acquire control", exact=True)
        release = self.page.get_by_role("button", name="Release control", exact=True)
        return acquire.count() > 0 or release.count() > 0

    def get_control_status(self) -> bool:
        """Get whether control is currently acquired for this schematic."""
        release = self.page.get_by_role("button", name="Release control", exact=True)
        return release.count() > 0

    def acquire_control(self) -> None:
        """Acquire control of the schematic if not already acquired."""
        acquire = self.page.get_by_role("button", name="Acquire control", exact=True)
        if acquire.count() > 0:
            acquire.click()
            self.page.get_by_role(
                "button", name="Release control", exact=True
            ).wait_for(state="visible", timeout=2000)
            sy.sleep(0.1)  # Wait for Core update

    def release_control(self) -> None:
        """Release control of the schematic if currently acquired."""
        release = self.page.get_by_role("button", name="Release control", exact=True)
        if release.count() > 0:
            release.click()
            self.page.get_by_role(
                "button", name="Acquire control", exact=True
            ).wait_for(state="visible", timeout=5000)
            sy.sleep(0.1)  # Wait for Core update

    def fit_view(self) -> None:
        """Fit the schematic view to its contents. The button also toggles fit view on
        resize, so a second click restores that setting."""
        fit = self.page.get_by_role("button", name="Fit view to contents", exact=True)
        pressed = fit.get_attribute("aria-pressed")
        flipped = "false" if pressed == "true" else "true"
        fit.click()
        expect(fit).to_have_attribute("aria-pressed", flipped)
        fit.click()
        expect(fit).to_have_attribute("aria-pressed", pressed or "false")

    def get_edit_status(self) -> bool:
        """Get whether edit is currently enabled for this schematic."""
        disable = self.page.get_by_role("button", name="Disable editing", exact=True)
        return disable.count() > 0

    def enable_edit(self) -> None:
        """Enable edit for the schematic if not already enabled."""
        enable = edit_toggle(self.page, "Enable editing")
        if enable.count() > 0:
            enable.click()
            self.page.get_by_role(
                "button", name="Disable editing", exact=True
            ).wait_for(state="visible", timeout=2000)
        sy.sleep(0.1)

    def disable_edit(self) -> None:
        """Disable edit for the schematic if currently enabled."""
        disable = self.page.get_by_role("button", name="Disable editing", exact=True)
        if disable.count() > 0:
            disable.click()
            edit_toggle(self.page, "Enable editing").wait_for(
                state="visible", timeout=2000
            )
        sy.sleep(0.1)

    def get_properties(self) -> Properties:
        """Get the current properties of the schematic.

        :returns: Dict with control_authority and show_control_legend keys.
        """
        self.layout.show_visualization_toolbar()
        click_past(self.page.get_by_text("Control", exact=True).first)

        control_authority = Authority(self.layout.get_input_field("Control Authority"))

        show_control_legend = self.layout.get_toggle("Show control state legend")

        return {
            "control_authority": control_authority,
            "show_control_legend": show_control_legend,
        }

    def get_symbol_count(self) -> int:
        """Get the number of symbol nodes on the schematic pane."""
        return self.page.locator(".react-flow__node").count()

    def wait_for_symbol_count(self, count: int) -> None:
        """Wait until the schematic pane holds count symbol nodes.

        :raises AssertionError: If the count differs after 5 seconds.
        """
        expect(self.page.locator(".react-flow__node")).to_have_count(
            count, timeout=5000
        )

    def control_legend_visible(self) -> bool:
        """Check if the control state legend is visible."""
        legend = self.page.locator(".pluto-legend")
        return legend.count() > 0 and legend.is_visible()
