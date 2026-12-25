#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable, Sequence
from typing import Literal, TypeVar
from uuid import UUID

from playwright.sync_api import Locator, expect

import synnax as sy
from console.channels import ChannelClient
from console.layout import LayoutClient
from console.multiedit import Colors
from console.notifications import click_past
from console.page import ConsolePage, PageType
from console.schematic.layers_panel import LayersPanel
from console.schematic.symbol import (
    Properties,
    Symbol,
    box_bottom,
    box_left,
    box_right,
    box_top,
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


def stored_node(stored: sy.Schematic, key: str) -> sy.schematic.Node:
    """Returns the node with the key in a stored schematic.

    :raises AssertionError: If the schematic has no node with the key.
    """
    node = next((n for n in stored.nodes if n.key == key), None)
    if node is None:
        raise AssertionError(f"No node {key}")
    return node


def _schematic_in(node: sy.panel.Node, tab: str) -> UUID | None:
    """The key of the schematic that the tab with the key shows in a panel tree."""
    if isinstance(node, sy.panel.SplitNode):
        return _schematic_in(node.first, tab) or _schematic_in(node.last, tab)
    for t in node.tabs:
        if (
            isinstance(t, sy.panel.ResourceTab)
            and str(t.key) == tab
            and t.resource.type == "schematic"
            and t.resource.key
        ):
            return UUID(t.resource.key)
    return None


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
        self._key: UUID | None = None

    @property
    def key(self) -> UUID:
        """The key of the schematic as the Core stores it. The page finds it by the key
        of its tab in the stored panels, so a schematic of the same name never matches.

        :raises AssertionError: If no stored panel shows the tab after 5 seconds.
        """
        if self._key is not None:
            return self._key
        tab = self._get_tab().get_attribute("data-tab-key")
        if tab is None:
            raise AssertionError(f"The tab of {self.page_name!r} has no key")

        def find() -> UUID | None:
            for panel in self.client.panels.retrieve():
                key = _schematic_in(panel.root, tab)
                if key is not None:
                    return key
            return None

        key = sy.poll(find, timeout=5, interval=0.1)
        if key is None:
            raise AssertionError(f"No stored panel shows the tab of {self.page_name!r}")
        self._key = key
        return key

    def select(self, symbols: list[Symbol]) -> None:
        """Replace the selection with `symbols` and show the Properties tab."""
        # A click on a node that is already selected keeps the rest of the selection,
        # so an empty spot of the canvas clears it first.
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

    def _open_toolbar_tab(self, name: str) -> None:
        """Open a tab of the toolbar from the toolbar's own tab bar, because the symbols
        tab draws its groups as tabs too, and the form of a symbol has a Control tab.

        :param name: The name of the tab, such as "Control".
        """
        bar = self.page.locator(".console-schematic__toolbar-tab-selector")
        click_past(bar.get_by_role("tab", name=name, exact=True))

    def _empty_x(self) -> float:
        """The x of an empty spot at the top of the canvas, relative to its pane. In
        edit mode the layers panel covers the left of the canvas, so the spot is right
        of the panel.
        """
        layers = self._container.locator(".console-schematic-layers")
        pane = self.pane_locator.bounding_box()
        box = layers.bounding_box() if layers.count() > 0 else None
        if pane is None or box is None:
            return 10
        return box["x"] + box["width"] - pane["x"] + 10

    @property
    def _container(self) -> Locator:
        """The element of the diagram that holds the focus for its keys."""
        return self.pane_locator.locator(
            "xpath=ancestor::*[contains(@class, 'pluto-diagram__container')][1]"
        )

    def empty_point(self) -> tuple[float, float]:
        """A point of empty canvas at the top of the pane, in page pixels."""
        pane = self.pane_locator.bounding_box()
        if pane is None:
            raise RuntimeError("Could not get schematic pane bounding box")
        return pane["x"] + self._empty_x(), pane["y"] + 10

    @property
    def layers(self) -> LayersPanel:
        """The Layers panel, which shows in edit mode."""
        return LayersPanel(page=self.page, container=self._container)

    @property
    def zoom(self) -> float:
        """The scale of the canvas, where 1 is actual size."""
        scale: float = self._container.locator(".react-flow__viewport").evaluate(
            "(el) => new DOMMatrix(getComputedStyle(el).transform).a"
        )
        return scale

    @property
    def selection_box(self) -> Locator:
        """The box that React Flow draws over a box selection. It covers the selected
        symbols, so a press in it lands on the box, not on the symbol under it.
        """
        return self._container.locator(".react-flow__nodesselection")

    def node(self, key: str) -> Locator:
        """The node with the key, such as a copy that has no Symbol."""
        return self._container.locator(f'.react-flow__node[data-id="{key}"]')

    def drawn(self) -> dict[str, tuple[float, float]]:
        """The position on the canvas that this Console draws each node at, by node
        key. Pan and zoom do not change it."""
        nodes: list[tuple[str, float, float]] = self._container.locator(
            ".react-flow__node"
        ).evaluate_all(
            """(els) => els.map((el) => {
                const { e, f } = new DOMMatrix(el.style.transform);
                return [el.dataset.id, e, f];
            })"""
        )
        return {key: (x, y) for key, x, y in nodes}

    def wait_for_drawn(
        self, check: Callable[[dict[str, tuple[float, float]]], bool], *, what: str
    ) -> dict[str, tuple[float, float]]:
        """Poll this Console until the nodes it draws pass ``check``, such as after an
        edit in another Console.

        :param check: Returns true when ``drawn`` is as expected.
        :param what: What ``check`` expects, for the failure message.
        :returns: The positions that passed.
        :raises AssertionError: If the check still fails after 5 seconds.
        """

        def passed() -> dict[str, tuple[float, float]] | None:
            drawn = self.drawn()
            return drawn if check(drawn) else None

        result = sy.poll(passed, timeout=5, interval=0.05)
        if result is None:
            raise AssertionError(f"Expected {what}, but drew {self.drawn()}")
        return result

    @staticmethod
    def node_key(symbol: Symbol) -> str:
        """The key of the node of ``symbol``, as the Core stores it."""
        if symbol.symbol_id is None:
            raise RuntimeError(f"Symbol {symbol.label} is not on a schematic")
        return symbol.symbol_id.removeprefix("rf__node-")

    def selected_keys(self) -> set[str]:
        """The keys of the selected nodes, group boxes included."""
        keys: list[str] = self._container.locator(
            ".react-flow__node.selected"
        ).evaluate_all("(els) => els.map((el) => el.dataset.id)")
        return set(keys)

    def wait_for_selection(self, keys: set[str]) -> None:
        """Wait until the selected nodes are exactly ``keys``.

        :raises AssertionError: If the selection differs after 5 seconds.
        """
        if sy.poll(
            lambda: True if self.selected_keys() == keys else None,
            timeout=5,
            interval=0.05,
        ):
            return
        raise AssertionError(
            f"Selected {sorted(self.selected_keys())}, expected {sorted(keys)}"
        )

    def box_select(self, symbols: Sequence[Symbol]) -> None:
        """Select ``symbols`` with a drag around them on the canvas. The drag starts
        30 px past their bottom right, so that point must be empty canvas.

        :raises AssertionError: If the selection is not ``symbols`` after the drag.
        """
        boxes = [symbol.position for symbol in symbols]
        start_x = max(box_right(b) for b in boxes) + 30
        start_y = max(box_bottom(b) for b in boxes) + 30
        end_x = min(box_left(b) for b in boxes) - 30
        end_y = min(box_top(b) for b in boxes) - 30
        self.page.mouse.move(start_x, start_y)
        self.page.mouse.down()
        self.page.mouse.move(end_x, end_y, steps=10)
        self.page.mouse.up()
        self.wait_for_selection({self.node_key(s) for s in symbols})
        expect(self.selection_box).to_be_visible()

    def press(self, keys: str, *, at: tuple[float, float] | None = None) -> None:
        """Press keys on the canvas without a click, so the selection stays. The
        pointer rests on empty canvas first, since the arrange keys hold still the
        symbol under it.

        :param keys: The keys as Playwright names them, such as "ControlOrMeta+G".
        :param at: Where the pointer rests, in page pixels, such as where a paste
            lands. Defaults to empty canvas.
        """
        x, y = at or self.empty_point()
        self.page.mouse.move(x, y)
        self._container.focus()
        self.layout.press_key(keys)

    def drag_channel_to_canvas(
        self,
        channel_name: str,
        *,
        channels: ChannelClient,
        onto: Symbol | None = None,
    ) -> None:
        """Drag a channel from the sidebar onto the canvas.

        :param channel_name: Name of the channel to drag.
        :param channels: ChannelClient for showing and hiding the channels sidebar.
        :param onto: The symbol to drop on. Defaults to empty canvas near the bottom
            right of the pane.
        """
        channels.show_channels()
        # The channel tree is windowed, so the item must scroll into the DOM first.
        item = channels.tree.wait_for_name("channel:", channel_name)
        if onto is not None:
            x, y = onto.center
        else:
            pane = self.pane_locator.bounding_box()
            if pane is None:
                raise RuntimeError("Could not get schematic pane bounding box")
            x = pane["x"] + pane["width"] * 0.8
            y = pane["y"] + pane["height"] * 0.8
        # A hover retries until it reaches the item, and it never presses.
        item.hover()
        self.page.mouse.down()
        self.page.mouse.move(x, y, steps=10)
        self.page.mouse.up()
        channels.hide_channels()

    def stored(self) -> sy.Schematic:
        """The schematic as the Core stores it.

        :raises AssertionError: If no stored panel shows the page's tab.
        :raises NotFoundError: If the Core holds no schematic with the page's key.
        """
        return self.client.schematics.retrieve(key=self.key)

    def wait_for_stored(
        self,
        check: Callable[[sy.Schematic], bool],
        *,
        what: str,
        timeout: float = 5,
    ) -> sy.Schematic:
        """Poll the Core until the stored schematic passes ``check``. The Console saves
        an edit a moment after it happens.

        :param check: Returns true when the stored schematic is as expected.
        :param what: What ``check`` expects, for the failure message.
        :param timeout: Seconds to poll before failing.
        :returns: The stored schematic that passed.
        :raises AssertionError: If the check still fails at the timeout.
        """

        def passed() -> sy.Schematic | None:
            stored = self.stored()
            return stored if check(stored) else None

        result = sy.poll(passed, timeout=timeout, interval=0.1)
        if result is None:
            raise AssertionError(f"Stored schematic never showed {what}")
        return result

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
        names = self.page.locator(".pluto-control-legend__name")
        return [name.inner_text().split("\n")[0].strip() for name in names.all()]

    def align(
        self,
        symbols: list[Symbol],
        alignment: AlignmentType,
    ) -> None:
        """
        Align multiple symbols using the schematic alignment controls.

        :param symbols: List of symbols to align (must have at least 2 symbols)
        :param alignment: The alignment type to apply
        :raises ValueError: If fewer than 2 symbols are provided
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

        for symbol in symbols:
            symbol.shift_click()

    def distribute(
        self,
        symbols: list[Symbol],
        distribution: DistributionType,
    ) -> None:
        """
        Distribute multiple symbols evenly using the schematic distribution controls.

        :param symbols: List of symbols to distribute (must have at least 3 symbols)
        :param distribution: The distribution type to apply ('horizontal' or 'vertical')
        :raises ValueError: If fewer than 3 symbols are provided (otherwise, nothing to
            distribute)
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
        """Connect two symbols by dragging from source handle to target handle.

        :raises AssertionError: If the Core stores no new line between the symbols.
        """
        ends = {self.node_key(source_symbol), self.node_key(target_symbol)}

        def lines(stored: sy.Schematic) -> int:
            return sum({e.source.node, e.target.node} == ends for e in stored.edges)

        before = lines(self.stored())
        source_x, source_y = self.find_symbol_handle(source_symbol, source_handle)
        target_x, target_y = self.find_symbol_handle(target_symbol, target_handle)

        self.page.mouse.move(source_x, source_y)
        self.page.mouse.down()
        self.page.mouse.move(target_x, target_y, steps=10)
        self.page.mouse.up()
        self.wait_for_stored(
            lambda s: lines(s) > before,
            what=f"a line from {source_symbol.label} to {target_symbol.label}",
        )

    def find_symbol_handle(
        self, symbol: Symbol, handle: OuterLocation
    ) -> tuple[float, float]:
        """Return the center of a symbol's connection handle on one side. A symbol can
        draw smaller than its box, as a valve on a thin pipe does, so its handles can
        sit inside the box. Of several handles on the side, this returns the one
        nearest the middle of that side of the box.

        :raises RuntimeError: If the symbol is not drawn, or has no handle there.
        """
        symbol_box = symbol.locator.bounding_box()
        if not symbol_box:
            raise RuntimeError(f"Could not get bounding box for symbol {symbol.label}")

        x, y, w, h = (
            symbol_box["x"],
            symbol_box["y"],
            symbol_box["width"],
            symbol_box["height"],
        )

        sides = {
            "left": (x, y + h / 2),
            "right": (x + w, y + h / 2),
            "top": (x + w / 2, y),
            "bottom": (x + w / 2, y + h),
        }

        if handle not in sides:
            valid_handles = ", ".join(sides.keys())
            raise ValueError(
                f"Invalid handle: {handle}. Must be one of: {valid_handles}"
            )

        side_x, side_y = sides[handle]
        handles = symbol.locator.locator(
            f'.react-flow__handle[data-handlepos="{handle}"]'
        ).all()
        centers = [
            (b["x"] + b["width"] / 2, b["y"] + b["height"] / 2)
            for b in (h.bounding_box() for h in handles)
            if b is not None
        ]
        if len(centers) == 0:
            raise RuntimeError(f"Symbol {symbol.label} has no handle on its {handle}")
        return min(centers, key=lambda c: (c[0] - side_x) ** 2 + (c[1] - side_y) ** 2)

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

    def _open_edge_style(self) -> None:
        self.layout.show_visualization_toolbar()
        self._open_toolbar_tab("Properties")
        self.open_selection_tab("style")

    def get_edge_variant(self) -> str:
        """Get the variant of the currently selected edge from the properties panel.

        An edge must be selected first (see select_edge).
        """
        self._open_edge_style()
        return self.layout.get_dropdown_value("Type")

    def set_edge_variant(self, variant: str) -> None:
        """Set the variant of the currently selected edge via the properties panel.

        An edge must be selected first (see select_edge).

        :param variant: The display name of the edge variant (e.g. "Electric signal").
        """
        self._open_edge_style()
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
        self.page.get_by_placeholder("Search symbols", exact=True).fill(name)
        item = symbols.locator(".console-schematic-symbols__button").filter(
            has=self.page.locator("small").get_by_text(name, exact=True)
        )
        click_past(item.first)
        self.layout.wait_for_hidden(self.page.locator(".console-schematic__change"))

    def set_authority(self, authority: int) -> None:
        """Set the control authority for the schematic page."""
        if authority > 255 or authority < 0:
            raise ValueError(
                f"Control authority must be between 0 and 255, got {authority}"
            )
        self._open_toolbar_tab("Control")
        self.layout.fill_input_field("Control authority", str(authority))

    def set_properties(
        self,
        *,
        control_authority: int | None = None,
        show_control_legend: bool | None = None,
    ) -> None:
        self._open_toolbar_tab("Control")

        if control_authority is not None:
            if control_authority < 0 or control_authority > 255:
                raise ValueError(
                    "Control authority must be between 0 and 255, got "
                    f"{control_authority}"
                )
            self.layout.fill_input_field("Control authority", str(control_authority))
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

        The toggle is gated on framer create, so a user without it never sees one. It
        also needs a symbol with a command channel.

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
        if self.get_control_status():
            return
        # The button shows only once the Console knows the command channels, so the
        # click waits for it.
        self.page.get_by_role("button", name="Acquire control", exact=True).click()
        self.page.get_by_role("button", name="Release control", exact=True).wait_for(
            state="visible", timeout=2000
        )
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
        self._open_toolbar_tab("Control")

        control_authority = Authority(self.layout.get_input_field("Control authority"))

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
