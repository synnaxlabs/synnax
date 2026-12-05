#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from abc import ABC, abstractmethod
from collections.abc import Iterator
from contextlib import contextmanager
from typing import TypedDict

from playwright.sync_api import FloatRect, Locator, Page, expect

import synnax as sy
from console.layout import LayoutClient
from console.notifications import click_past
from x.control import Authority
from x.notation import Notation


class Properties(TypedDict, total=False):
    """The values a schematic or one of its symbols shows in its Console forms. Forms
    show channels by name, not by key."""

    channel: str
    state_channel: str
    command_channel: str
    activation_delay: float
    show_control_chip: bool
    mode: sy.schematic.ButtonMode
    notation: Notation
    precision: int
    averaging_window: int
    stale_timeout: int
    control_authority: Authority
    show_control_legend: bool


def edit_toggle(page: Page, name: str) -> Locator:
    """Return the edit toggle of the diagram controls, labeled name. The toolbar of a
    schematic that is not editable shows an action of the same name.
    """
    return page.locator(".console-controls").get_by_role(
        "button", name=name, exact=True
    )


def option_text(value: float) -> str:
    """Return the text of an option value, with no digits lost and no trailing ".0"."""
    return repr(value).removesuffix(".0")


""" Symbol Box helpers """


def box_left(box: FloatRect) -> float:
    """Left edge x-coordinate."""
    return box["x"]


def box_right(box: FloatRect) -> float:
    """Right edge x-coordinate."""
    return box["x"] + box["width"]


def box_top(box: FloatRect) -> float:
    """Top edge y-coordinate."""
    return box["y"]


def box_bottom(box: FloatRect) -> float:
    """Bottom edge y-coordinate."""
    return box["y"] + box["height"]


def box_center_x(box: FloatRect) -> float:
    """Center x-coordinate."""
    return box["x"] + box["width"] / 2


def box_center_y(box: FloatRect) -> float:
    """Center y-coordinate."""
    return box["y"] + box["height"] / 2


class Symbol(ABC):
    """Base class for all schematic symbols"""

    page: Page
    layout: LayoutClient
    locator: Locator
    symbol_id: str | None
    label: str
    rotatable: bool
    _symbol_type: str
    _symbol_group: str | None = None
    # The key of the form tab that holds the enumeration picker of the symbol.
    _enumeration_tab: str = "telemetry"

    def __init__(self, *, label: str, symbol_type: str, rotatable: bool = False):
        """Initialize a symbol with configuration parameters.

        The symbol is not yet attached to a schematic. Call
        schematic.create_symbol(symbol) to add it to the schematic.

        :param label: Display label for the symbol
        :param symbol_type: The type of symbol (e.g., "Valve", "Button", "Three way")
        :param rotatable: Whether the symbol can be rotated (default: False)
        """
        if label.strip() == "":
            raise ValueError("Label cannot be empty")

        self.label = label
        self._symbol_type = symbol_type
        self.rotatable = rotatable
        self.symbol_id = None

    def create(self, layout: LayoutClient) -> None:
        """Attach this symbol to a schematic (called by Schematic.create_symbol).

        This method adds the symbol to the schematic UI using the SymbolToolbar factory.

        :param layout: LayoutClient for UI interactions (includes notifications)
        """
        from console.schematic.symbol_toolbar import SymbolToolbar

        self.page = layout.page
        self.layout = layout
        self.notifications = layout.notifications

        toolbar = SymbolToolbar(self.layout)
        self.symbol_id = toolbar.add_symbol(self._symbol_type, group=self._symbol_group)
        self.locator = self.page.get_by_test_id(self.symbol_id)
        self.set_label(self.label)
        self._apply_properties()

    @abstractmethod
    def _apply_properties(self) -> None:
        """Apply symbol-specific configuration after being added to schematic.

        This method should call set_properties() with the symbol's configuration.
        """

    def _disable_edit_mode(self) -> None:
        # Callers press or hold the symbol next, which goes through the hit test.
        self.notifications.close_all()
        disable_btn = self.page.get_by_role(
            "button", name="Disable editing", exact=True
        )
        if disable_btn.count() > 0:
            click_past(disable_btn)
            edit_toggle(self.page, "Enable editing").wait_for(
                state="visible", timeout=3000
            )

    def _enable_edit_mode(self) -> None:
        # Callers then click or drag the symbol through the hit test.
        self.notifications.close_all()
        enable_editing_link = self.page.get_by_text("enable editing", exact=False)
        if enable_editing_link.count() > 0:
            click_past(enable_editing_link)
            self.page.get_by_role(
                "button", name="Disable editing", exact=True
            ).wait_for(state="visible", timeout=2000)
            return
        enable_btn = edit_toggle(self.page, "Enable editing")
        if enable_btn.count() > 0:
            click_past(enable_btn)

    def click(self) -> None:
        """Click the symbol to select it."""
        self.locator.wait_for(state="visible", timeout=5000)
        self.layout.click(self.locator)

    def shift_click(self) -> None:
        """Click the symbol with Shift held, to add it to the selection or remove it."""
        self.layout.shift_click(self.locator)

    def set_label(self, label: str) -> None:
        self.click()
        selected_node = self.page.locator(".react-flow__node.selected")
        selected_node.wait_for(state="visible", timeout=5000)
        self.layout.show_visualization_toolbar()
        # A symbol added from the Symbols tab keeps that tab open.
        self.open_properties_tab()
        label_tab = self.page.locator("[data-tab-key='label']").last
        label_tab.wait_for(state="visible", timeout=5000)
        click_past(label_tab)
        self.layout.fill_input_field("Text", label)
        self.label = label

    def channel_trigger(self, section: str) -> Locator:
        """The channel select in the form section with the given title."""
        return self.layout.form_section(section).locator(".pluto-channel__trigger")

    def set_channel(self, *, section: str, channel_name: str) -> None:
        if channel_name is not None:
            click_past(self.channel_trigger(section))
            self.layout.select_from_dropdown(
                channel_name, placeholder="Search", exact=True
            )

    def open_form_tab(self, tab: str) -> None:
        """Select the symbol and open a tab of its form.

        :param tab: The key of the tab, such as "telemetry", "control", "style", or
            "label".
        """
        self.click()
        self.open_properties_tab()
        # The toolbar has its own Control tab, which renders before the form's.
        click_past(self.page.locator(f"[data-tab-key='{tab}']").last)

    def bind_state(
        self, *, channel: str | None = None, command: str | None = None
    ) -> None:
        """Bind the one state of a symbol node to a channel and a command channel.

        :param channel: The name of the channel that the state reads.
        :param command: The name of the channel that its commands write.
        """
        if channel is not None:
            self.open_form_tab("telemetry")
            self._pick_channel(self.layout.form_section("Source"), channel)
        if command is not None:
            self.open_form_tab("control")
            self._pick_channel(self.layout.form_item("Command", "Channel"), command)

    def state_channels(self) -> tuple[str, str]:
        """Return the names of the channel and the command channel that the one state
        of a symbol node is bound to."""
        self.open_form_tab("telemetry")
        channel = self._channel_name(self.layout.form_section("Source"))
        self.open_form_tab("control")
        command = self._channel_name(self.layout.form_item("Command", "Channel"))
        return channel, command

    def choose_command(self, name: str) -> None:
        """Pick a command in the menu that a click opens while the symbol's state is
        unknown.

        :param name: The name of the command, such as "Open".
        """
        menu = self.page.get_by_label("Commands", exact=True)
        click_past(menu.get_by_role("menuitem", name=name, exact=True))

    def _pick_channel(self, container: Locator, name: str) -> None:
        click_past(container.locator(".pluto-channel__trigger"))
        self.layout.select_from_dropdown(name, placeholder="Search", exact=True)

    @staticmethod
    def _channel_name(container: Locator) -> str:
        return container.locator(".pluto-channel__trigger").inner_text().strip()

    def set_value(self, value: float) -> None:
        """Set the symbol's value if applicable. Default implementation does nothing."""

    def press(self) -> None:
        """Press/activate the symbol if applicable. Default implementation does
        nothing.
        """

    @contextmanager
    def hold(self) -> Iterator[None]:
        """Press and hold the symbol, releasing on exit."""
        self._disable_edit_mode()
        pos = self.position
        self.page.mouse.move(box_center_x(pos), box_center_y(pos))
        self.page.mouse.down()
        try:
            yield
        finally:
            self.page.mouse.up()

    def press_and_hold(self, *, delay: sy.TimeSpan = sy.TimeSpan.SECOND) -> None:
        """Press the symbol, hold for ``delay``, then release."""
        with self.hold():
            self.page.wait_for_timeout(int(delay.milliseconds))

    def move(self, *, delta_x: int, delta_y: int) -> None:
        """Move the symbol by the specified number of pixels using drag"""
        pos = self.position
        start_x = box_center_x(pos)
        start_y = box_center_y(pos)
        target_x = start_x + delta_x
        target_y = start_y + delta_y

        # Move
        self.page.mouse.move(start_x, start_y)
        self.page.mouse.down()
        self.page.mouse.move(target_x, target_y, steps=10)
        self.page.mouse.up()
        sy.sleep(0.1)  # CI flakiness

    @property
    def position(self) -> FloatRect:
        """Get the symbol's bounding box for alignment checks.

        :raises RuntimeError: If the symbol's bounding box cannot be retrieved
        """
        box = self.locator.bounding_box()
        if not box:
            raise RuntimeError(
                f"Could not get bounding box for symbol {self.symbol_id}"
            )
        return box

    @property
    def center(self) -> tuple[float, float]:
        """The x and y of the center of the symbol's bounding box."""
        box = self.position
        return box_center_x(box), box_center_y(box)

    @property
    def extent(self) -> FloatRect:
        """Get the symbol's bounding box with its labels and badges above and below
        it, the box that the Console distributes vertically.

        :raises RuntimeError: If the symbol's bounding box cannot be retrieved
        """
        box = self.position
        top, bottom = box_top(box), box_bottom(box)
        for item in self.locator.locator(".pluto-grid__item").all():
            item_box = item.bounding_box()
            if item_box is None:
                continue
            top = min(top, box_top(item_box))
            bottom = max(bottom, box_bottom(item_box))
        return FloatRect(x=box["x"], y=top, width=box["width"], height=bottom - top)

    @property
    def colored(self) -> Locator:
        """The element that carries the symbol's `--pluto-symbol-color` style."""
        return self.locator.locator(".lyra-symbol-colored").first

    @property
    def stroked(self) -> Locator:
        """The first shape of a symbol node's drawing that a paint gives a stroke."""
        return self.locator.locator(".pluto-symbol__drawing [style*='stroke']").first

    @property
    def stale_indicator(self) -> Locator:
        """The indicator the symbol shows while its data is stale."""
        return self.locator.get_by_role("img", name="Stale")

    def delete(self) -> None:
        self.click()
        self.layout.press_delete()

    def toggle_absolute_control(self) -> None:
        """Toggle absolute control authority for this symbol by clicking its control
        chip button.
        """
        # Locate the control chip button within this specific symbol's container
        control_chip = self.locator.locator(".pluto-control-chip").first
        self.layout.click(control_chip)

    def get_properties(self, *, tab: str = "Symbols") -> Properties:
        """
        Get the current properties of the symbol.

        Base implementation opens the Properties panel and optionally selects a tab.
        Subclasses should call super().get_properties(tab="TabName") to open the correct
        tab.

        :param tab: Optional tab name to select (e.g., "Control", "Telemetry", "Style")
        :returns: Empty dict - subclasses should populate with actual properties
        """
        self.click()
        self.open_properties_tab()
        if tab:
            click_past(self.page.get_by_text(tab).last)
        return {}

    def open_properties_tab(self) -> None:
        """Open the symbol Properties tab."""
        # The setters that follow click the form through the hit test.
        self.notifications.close_all()
        click_past(self.page.get_by_text("Properties"))

    def _enumeration_picker(self) -> Locator:
        """Open the tab of the symbol's form that holds its enumeration picker, and
        return the picker."""
        self._enable_edit_mode()
        self.open_form_tab(self._enumeration_tab)
        return self.page.get_by_role("button", name=re.compile(r"^Enumeration\b"))

    def set_enumeration(self, name: str) -> None:
        """Make a symbol that draws states draw the entries of an enumeration.

        :param name: The name of the enumeration to pick.
        """
        click_past(self._enumeration_picker())
        self.layout.select_from_dropdown(
            name, placeholder="Search enumerations", exact=True
        )

    def rename_entry(self, enumeration: str, *, row: int, name: str) -> None:
        """Rename an entry of an enumeration from the Edit view of the symbol's
        enumeration picker.

        :param enumeration: The name of the enumeration.
        :param row: The row of the entry, from 1.
        :param name: The new name.
        """
        click_past(self._enumeration_picker())
        dialog = self.layout.dialog
        option = dialog.get_by_role("option", name=enumeration, exact=True)
        option.click(button="right")
        click_past(self.page.get_by_role("menuitem", name="Edit", exact=True))
        self._commit(f"Name {row}", name)
        self._close_dialog()

    def create_enumeration(
        self, name: str, entries: list[sy.enumeration.Entry]
    ) -> None:
        """Create an enumeration in the create modal that the picker opens, which the
        symbol then draws.

        :param name: The name of the new enumeration.
        :param entries: Its entries, in order. A new enumeration starts with one blank
            entry, which takes the first.
        """
        picker = self._enumeration_picker()
        click_past(picker)
        click_past(
            self.layout.dialog.get_by_role("option", name="New enumeration", exact=True)
        )
        modal = self.page.locator(self.layout.MODAL_SELECTOR)
        modal.wait_for(state="visible", timeout=5000)
        modal.get_by_label("Enumeration name", exact=True).fill(name)
        for row, entry in enumerate(entries, start=1):
            if row > 1:
                click_past(modal.get_by_role("button", name="Add entry", exact=True))
            self._commit(f"Name {row}", entry.name)
            self._commit(f"Value {row}", option_text(entry.value))
        click_past(modal.get_by_role("button", name="Create", exact=True))
        modal.wait_for(state="hidden", timeout=5000)
        expect(picker).to_contain_text(name, timeout=5000)

    def _close_dialog(self) -> None:
        """Press Escape until the open dropdown closes. A view in it closes first."""
        dialog = self.layout.dialog
        for _ in range(3):
            if not dialog.is_visible():
                return
            self.page.keyboard.press("Escape")
        expect(dialog).to_be_hidden(timeout=5000)

    def _commit(self, label: str, text: str) -> None:
        """Type into a cell of the entries grid, then blur it to commit the text."""
        cell = self.page.get_by_label(label, exact=True)
        cell.fill(text)
        cell.blur()
