#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable

from playwright.sync_api import expect

import synnax as sy
from console.case import ConsoleCase
from console.schematic import Schematic, Symbol, Valve
from x import random_name

GRID = 6


def _node(stored: sy.Schematic, key: str) -> sy.schematic.Node:
    node = next((n for n in stored.nodes if n.key == key), None)
    if node is None:
        raise AssertionError(f"No node {key}")
    return node


def _z(stored: sy.Schematic, key: str) -> int:
    return _node(stored, key).z_index


def _stack(stored: sy.Schematic) -> dict[str, tuple[str | None, int]]:
    """The parent and z index of each node, by node key."""
    return {n.key: (n.parent, n.z_index) for n in stored.nodes}


class LayersAndView(ConsoleCase):
    """Reorder and nest symbols in the Layers panel, resize it, nudge a symbol with
    snapping on and off, and zoom with the keys. Then reload the Console and check the
    panel width, the snap state, and the stored order and parents.
    """

    def run(self) -> None:
        name = f"layers_and_view_{random_name()}"
        schematic = self.console.pages.create(Schematic, name)
        self._cleanup_pages.append(schematic.page_name)
        symbols: list[Symbol] = []
        for i, x in enumerate((-180, -60, 60, 180)):
            symbol = schematic.create_symbol(Valve(label=f"valve_{'abcd'[i]}"))
            symbol.move(delta_x=x, delta_y=60)
            symbols.append(symbol)
        a, b, c, d = symbols
        schematic.select([c, d])
        schematic.press("ControlOrMeta+G")
        stored = schematic.wait_for_stored(
            lambda s: any(n.config.variant == "group_box" for n in s.nodes),
            what="the group",
        )
        group = next(n.key for n in stored.nodes if n.config.variant == "group_box")

        self.test_reorder(schematic, below=a, above=b)
        self.test_nest(schematic, symbol=b, group=group)
        width = self.test_resize(schematic)
        self.test_nudge(schematic, symbol=a)
        self.test_zoom(schematic, symbol=a)
        self.test_reload(schematic, name=name, width=width, symbol=a)

    def test_reorder(
        self, schematic: Schematic, *, below: Symbol, above: Symbol
    ) -> None:
        """Test that a drag of an item over another in the panel puts its symbol in
        front.
        """
        self.log("Testing a reorder in the layers panel")
        layers = schematic.layers
        layers.show()
        low, high = Schematic.node_key(below), Schematic.node_key(above)
        order = layers.keys()
        assert order.index(high) < order.index(low), (
            f"Expected {above.label} over {below.label} before the drag, got {order}"
        )
        layers.drag(low, onto=high, zone="before")
        schematic.wait_for_stored(
            lambda s: _z(s, low) > _z(s, high), what=f"{below.label} in front"
        )

    def test_nest(self, schematic: Schematic, *, symbol: Symbol, group: str) -> None:
        """Test that a drag of an item into a group in the panel moves its symbol in."""
        self.log("Testing a move into a group in the layers panel")
        key = Schematic.node_key(symbol)
        schematic.layers.drag(key, onto=group, zone="inside")
        schematic.wait_for_stored(
            lambda s: _node(s, key).parent == group, what=f"{symbol.label} in the group"
        )

    def test_resize(self, schematic: Schematic) -> float:
        """Test a drag of the edge of the panel.

        :returns: The width of the panel.
        """
        self.log("Testing a resize of the layers panel")
        layers = schematic.layers
        before = layers.width
        layers.resize(60)
        width = sy.poll(
            lambda: layers.width if abs(layers.width - before - 60) < 2 else None,
            timeout=5,
            interval=0.1,
        )
        assert width is not None, f"Expected the panel {before + 60} wide"
        return width

    def test_nudge(self, schematic: Schematic, *, symbol: Symbol) -> None:
        """Test that an arrow key moves a symbol to the next grid line with snapping
        on, and by one unit after Ctrl+' turns it off.
        """
        self.log("Testing nudges with snapping on and off")
        key = Schematic.node_key(symbol)
        snap = schematic.page.get_by_role("button", name="Snap", exact=True)
        expect(snap).to_have_attribute("aria-pressed", "true")
        symbol.click()
        schematic.wait_for_selection({key})
        dx, dy = self._nudge(schematic, key)
        assert 0 < dx <= GRID and dy == 0, f"Expected a grid step, got {(dx, dy)}"
        schematic.press("ControlOrMeta+Quote")
        expect(snap).to_have_attribute("aria-pressed", "false")
        step = self._nudge(schematic, key)
        assert step == (1, 0), f"Expected a step of 1, got {step}"

    def _nudge(self, schematic: Schematic, key: str) -> tuple[float, float]:
        """Press the right arrow on the focused node, as after a click on it, and return
        how far it moved. React Flow moves the selection only from a focused node.
        """
        start = _node(schematic.stored(), key).position
        schematic.node(key).focus()
        schematic.page.keyboard.press("ArrowRight")
        stored = schematic.wait_for_stored(
            lambda s: _node(s, key).position != start, what="the nudge"
        )
        end = _node(stored, key).position
        return end.x - start.x, end.y - start.y

    def test_zoom(self, schematic: Schematic, *, symbol: Symbol) -> None:
        """Test the zoom keys: Ctrl+=, Shift+0, Ctrl+-, Shift+1, and Shift+2."""
        self.log("Testing the zoom keys")

        def settled() -> float:
            # A zoom key animates for 200 ms, so two equal reads 250 ms apart mean the
            # view has stopped.
            reads: list[float] = []

            def stopped() -> float | None:
                reads.append(schematic.zoom)
                return reads[-1] if len(reads) > 1 and reads[-1] == reads[-2] else None

            got = sy.poll(stopped, timeout=5, interval=0.25)
            assert got is not None, f"Expected the zoom to stop, read {reads}"
            return got

        def zoom(keys: str, check: Callable[[float], bool], what: str) -> float:
            schematic.press(keys)
            sy.poll(
                lambda: True if check(schematic.zoom) else None,
                timeout=5,
                interval=0.05,
            )
            got = settled()
            assert check(got), f"Expected {keys} to {what}, zoom {got}"
            return got

        # A new schematic opens at actual size, so Shift+0 comes after a zoom in.
        start = settled()
        zoom("ControlOrMeta+Equal", lambda z: z > start, "zoom in")
        smaller = zoom("Shift+0", lambda z: abs(z - 1) < 1e-3, "show actual size")
        for _ in range(4):

            def below(z: float, was: float = smaller) -> bool:
                return z < was

            smaller = zoom("ControlOrMeta+Minus", below, "zoom out")
        fit = zoom("Shift+1", lambda z: z > smaller, "fit the symbols")
        pane = schematic.pane_locator.bounding_box() if schematic.pane_locator else None
        assert pane is not None
        for key in (n.key for n in schematic.stored().nodes):
            box = schematic.node(key).bounding_box()
            assert box is not None and box["x"] >= pane["x"], f"Expected {key} in view"
            assert box["x"] + box["width"] <= pane["x"] + pane["width"]
            assert box["y"] >= pane["y"]
            assert box["y"] + box["height"] <= pane["y"] + pane["height"]
        zoom("Shift+2", lambda z: z > fit, f"zoom to {symbol.label}")

    def test_reload(
        self, schematic: Schematic, *, name: str, width: float, symbol: Symbol
    ) -> None:
        """Test that a reload keeps the panel width, the snap state, and the stored
        order and parents.
        """
        self.log("Testing the panel and the view after a reload")
        before = schematic.stored()
        self.console.reload(saved=True)
        schematic = self.console.pages.open(Schematic, name)
        schematic.enable_edit()
        layers = schematic.layers
        layers.show()
        assert abs(layers.width - width) < 2, (
            f"Expected the panel {width} wide, got {layers.width}"
        )
        snap = schematic.page.get_by_role("button", name="Snap", exact=True)
        expect(snap).to_have_attribute("aria-pressed", "false")
        assert _stack(schematic.stored()) == _stack(before), (
            f"Expected the order and parents to stay: before {_stack(before)}, "
            f"after {_stack(schematic.stored())}"
        )
        # The view fits the symbols on open, so the panel can cover the leftmost one.
        layers.hide()
        key = Schematic.node_key(symbol)
        symbol.click()
        schematic.wait_for_selection({key})
        step = self._nudge(schematic, key)
        assert step == (1, 0), f"Expected snapping off, got a step {step}"
