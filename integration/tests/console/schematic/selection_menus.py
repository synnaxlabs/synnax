#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from console.case import ConsoleCase
from console.schematic import Schematic, Symbol, Valve
from console.schematic.symbol import box_center_x, box_center_y
from x import random_name


def _center(symbol: Symbol) -> tuple[float, float]:
    box = symbol.position
    return box_center_x(box), box_center_y(box)


class SelectionMenus(ConsoleCase):
    """Open the menu on a box selection and drop a channel into it, with the real
    mouse. The box that React Flow draws over the selection covers the symbols, so each
    press lands on the box first.
    """

    def setup(self) -> None:
        super().setup()
        suffix = random_name()
        self.index_ch = self.client.channels.create(
            name=f"selection_menus_index_{suffix}", is_index=True
        )
        self.state_ch = self.client.channels.create(
            name=f"selection_menus_state_{suffix}",
            data_type=sy.DataType.UINT8,
            index=self.index_ch.key,
        )
        self.schematic_name = f"selection_menus_{suffix}"

    def teardown(self) -> None:
        with self._try_to("delete the channels"):
            self.client.channels.delete([self.state_ch.key, self.index_ch.key])
        super().teardown()

    def run(self) -> None:
        schematic = self.console.pages.create(Schematic, self.schematic_name)
        self._cleanup_pages.append(schematic.page_name)
        a = schematic.create_symbol(Valve(label="valve_a"))
        a.move(delta_x=-150, delta_y=0)
        b = schematic.create_symbol(Valve(label="valve_b"))
        c = schematic.create_symbol(Valve(label="valve_c"))
        c.move(delta_x=150, delta_y=0)
        schematic.connect_symbols(
            source_symbol=a,
            source_handle="right",
            target_symbol=b,
            target_handle="left",
        )
        symbols = [a, b, c]
        keys = {Schematic.node_key(s) for s in symbols}

        schematic.box_select(symbols)
        self.test_menu_on_symbol(schematic, symbol=b, keys=keys)
        self.test_menu_on_empty_space(schematic, between=(b, c), keys=keys)
        self.test_menu_on_line(schematic, line=(a, b), keys=keys)
        self.test_menu_key(schematic, keys=keys)
        self.test_menu_on_canvas(schematic)
        self.test_drop_on_symbol(schematic, symbols=[b, c], onto=c)

    def test_menu_on_symbol(
        self, schematic: Schematic, *, symbol: Symbol, keys: set[str]
    ) -> None:
        """Test that a right-click on a symbol in the box keeps the selection."""
        self.log("Testing a right-click on a symbol in the selection box")
        menu = schematic.ctx_menu.open_at(*_center(symbol))
        schematic.wait_for_selection(keys)
        assert menu.has_option("Group"), "Expected the menu of the selection"
        menu.close()

    def test_menu_on_empty_space(
        self, schematic: Schematic, *, between: tuple[Symbol, Symbol], keys: set[str]
    ) -> None:
        """Test that a right-click on empty space in the box keeps the selection."""
        self.log("Testing a right-click on empty space in the selection box")
        (ax, ay), (bx, by) = _center(between[0]), _center(between[1])
        menu = schematic.ctx_menu.open_at((ax + bx) / 2, (ay + by) / 2)
        schematic.wait_for_selection(keys)
        assert menu.has_option("Group"), "Expected the menu of the selection"
        menu.close()

    def test_menu_on_line(
        self, schematic: Schematic, *, line: tuple[Symbol, Symbol], keys: set[str]
    ) -> None:
        """Test that a right-click on a selected line in the box keeps the selection."""
        self.log("Testing a right-click on a line in the selection box")
        source, target = line
        x, y = schematic.find_symbol_handle(source, "right")
        tx, ty = schematic.find_symbol_handle(target, "left")
        menu = schematic.ctx_menu.open_at((x + tx) / 2, (y + ty) / 2)
        schematic.wait_for_selection(keys)
        assert menu.has_option("Group"), "Expected the menu of the selection"
        menu.close()

    def test_menu_key(self, schematic: Schematic, *, keys: set[str]) -> None:
        """Test that Shift+F10 opens the menu of the selection."""
        self.log("Testing Shift+F10 on the selection")
        schematic.press("Shift+F10")
        menu = schematic.ctx_menu
        menu.wait_open()
        schematic.wait_for_selection(keys)
        assert menu.has_option("Group"), "Expected the menu of the selection"
        menu.close()

    def test_menu_on_canvas(self, schematic: Schematic) -> None:
        """Test that a right-click outside the box opens the menu of the canvas."""
        self.log("Testing a right-click on the canvas outside the selection box")
        menu = schematic.ctx_menu.open_at(*schematic.empty_point())
        assert menu.has_option("Select all"), "Expected the menu of the canvas"
        assert not menu.has_option("Group"), "Expected no menu of the selection"
        menu.close()

    def test_drop_on_symbol(
        self, schematic: Schematic, *, symbols: list[Symbol], onto: Symbol
    ) -> None:
        """Test that a channel dropped on a symbol in the box binds that symbol."""
        self.log("Testing a channel drop on a symbol in the selection box")
        schematic.box_select(symbols)
        schematic.drag_channel_to_canvas(
            self.state_ch.name, channels=self.console.channels, onto=onto
        )
        key = Schematic.node_key(onto)

        def bound(stored: sy.Schematic) -> bool:
            node = next((n for n in stored.nodes if n.key == key), None)
            states = getattr(node.config, "states", []) if node is not None else []
            channel = self.state_ch.key
            return any(getattr(s.source, "key", None) == channel for s in states)

        stored = schematic.wait_for_stored(
            bound, what=f"{onto.label} bound to {self.state_ch.name}"
        )
        assert len(stored.nodes) == 3, f"Expected no new symbol, got {stored.nodes}"
