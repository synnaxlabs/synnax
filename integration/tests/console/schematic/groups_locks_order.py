#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from playwright.sync_api import expect

import synnax as sy
from console.case import ConsoleCase
from console.schematic import Schematic, Symbol, Valve
from console.schematic.symbol import box_center_x, box_center_y
from x import random_name


def _center(symbol: Symbol) -> tuple[float, float]:
    box = symbol.position
    return box_center_x(box), box_center_y(box)


def _node(stored: sy.Schematic, key: str) -> sy.schematic.Node | None:
    return next((n for n in stored.nodes if n.key == key), None)


def _groups(stored: sy.Schematic) -> list[sy.schematic.Node]:
    return [n for n in stored.nodes if n.config.variant == "group_box"]


def _z(stored: sy.Schematic, key: str) -> int:
    node = _node(stored, key)
    if node is None:
        raise AssertionError(f"No node {key}")
    return node.z_index


def _drawn_z(schematic: Schematic, key: str) -> int:
    """The z-index that the Console draws the node at."""
    z: str = schematic.node(key).evaluate("(el) => el.style.zIndex")
    return int(z)


def _name(stored: sy.Schematic, key: str) -> str | None:
    node = _node(stored, key)
    if node is None:
        raise AssertionError(f"No node {key}")
    return getattr(node.config, "name", None)


def _mirrored(stored: sy.Schematic, key: str) -> bool:
    node = _node(stored, key)
    if node is None:
        raise AssertionError(f"No node {key}")
    return bool(getattr(node.config, "mirrored", False))


def _saved(
    stored: sy.Schematic,
) -> dict[str, tuple[str | None, bool, int, bool, str | None]]:
    """The fields of each node that this test edits, by node key."""
    return {
        n.key: (
            n.parent,
            n.locked,
            n.z_index,
            getattr(n.config, "mirrored", False),
            getattr(n.config, "name", None),
        )
        for n in stored.nodes
    }


class GroupsLocksOrder(ConsoleCase):
    """Group, lock, order, and flip symbols with their keys and menus, and name the
    group. Then reload the Console and check that it reads each one back as it stored
    it.
    """

    def run(self) -> None:
        name = f"groups_locks_order_{random_name()}"
        schematic = self.console.pages.create(Schematic, name)
        self._cleanup_pages.append(schematic.page_name)
        # The box drawn from c to d in test_press_on_lock must touch no other symbol.
        a = schematic.create_symbol(Valve(label="valve_a"))
        a.move(delta_x=-260, delta_y=-110)
        b = schematic.create_symbol(Valve(label="valve_b"))
        b.move(delta_x=-90, delta_y=-110)
        d = schematic.create_symbol(Valve(label="valve_d"))
        d.move(delta_x=230, delta_y=-110)
        c = schematic.create_symbol(Valve(label="valve_c"))
        c.move(delta_x=90, delta_y=110)
        e = schematic.create_symbol(Valve(label="valve_e"))
        e.move(delta_x=-200, delta_y=130)
        schematic.connect_symbols(
            source_symbol=a,
            source_handle="right",
            target_symbol=b,
            target_handle="left",
        )

        self.test_group(schematic, members=(a, b))
        self.test_lock(schematic, locked=c, other=e)
        self.test_press_on_lock(schematic, locked=c, target=d)
        self.test_order(schematic, symbol=d, other=c)
        self.test_flip(schematic, symbol=d)
        self.test_reload(schematic, name=name, member=a, locked=c, ordered=d, behind=c)

    def test_group(
        self, schematic: Schematic, *, members: tuple[Symbol, Symbol]
    ) -> None:
        """Test Ctrl+G, a click and a double-click on a member, Esc, Ctrl+Shift+G, and
        an undo of the ungroup.
        """
        self.log("Testing groups")
        a, b = members
        keys = {Schematic.node_key(a), Schematic.node_key(b)}
        schematic.select([a, b])
        schematic.press("ControlOrMeta+G")
        stored = schematic.wait_for_stored(
            lambda s: len(_groups(s)) == 1, what="one group"
        )
        group = _groups(stored)[0].key
        parents = {n.parent for n in stored.nodes if n.key in keys}
        assert parents == {group}, f"Expected both members in {group}, got {parents}"

        a.click()
        schematic.wait_for_selection(keys | {group})
        schematic.page.mouse.dblclick(*_center(a))
        schematic.wait_for_selection({Schematic.node_key(a)})
        schematic.press("Escape")
        schematic.wait_for_selection(keys | {group})

        schematic.press("ControlOrMeta+Shift+G")
        schematic.wait_for_stored(lambda s: len(_groups(s)) == 0, what="no group")
        schematic.press("ControlOrMeta+Z")
        stored = schematic.wait_for_stored(
            lambda s: len(_groups(s)) == 1, what="the group after an undo"
        )
        parents = {n.parent for n in stored.nodes if n.key in keys}
        assert parents == {_groups(stored)[0].key}, (
            "Expected the members back in the group"
        )

    def test_lock(self, schematic: Schematic, *, locked: Symbol, other: Symbol) -> None:
        """Test that Ctrl+Shift+L locks, that one undo takes the lock back, and that a
        delete of the selection keeps the locked symbol.
        """
        self.log("Testing locks")
        key = Schematic.node_key(locked)

        def is_locked(want: bool) -> None:
            schematic.wait_for_stored(
                lambda s: getattr(_node(s, key), "locked", None) is want,
                what=f"{locked.label} locked {want}",
            )

        schematic.select([locked])
        schematic.press("ControlOrMeta+Shift+L")
        is_locked(True)
        schematic.press("ControlOrMeta+Z")
        is_locked(False)
        schematic.press("ControlOrMeta+Shift+L")
        is_locked(True)

        other.shift_click()
        other_key = Schematic.node_key(other)
        schematic.wait_for_selection({key, other_key})
        schematic.press("Delete")
        stored = schematic.wait_for_stored(
            lambda s: _node(s, other_key) is None, what=f"{other.label} deleted"
        )
        assert _node(stored, key) is not None, "Expected the locked symbol to stay"

    def test_press_on_lock(
        self, schematic: Schematic, *, locked: Symbol, target: Symbol
    ) -> None:
        """Test that a drag from a locked symbol draws a selection box, and leaves the
        symbol in place.
        """
        self.log("Testing a drag that starts on a locked symbol")
        key = Schematic.node_key(locked)
        before = _node(schematic.stored(), key)
        x, y = _center(locked)
        box = target.position
        schematic.page.mouse.move(x, y)
        schematic.page.mouse.down()
        schematic.page.mouse.move(box["x"] + box["width"] + 30, box["y"] - 30, steps=10)
        schematic.page.mouse.up()
        schematic.wait_for_selection({Schematic.node_key(target)})
        assert before is not None
        moved = sy.poll(
            lambda: (
                True
                if getattr(_node(schematic.stored(), key), "position", None)
                != before.position
                else None
            ),
            timeout=1,
            interval=0.1,
        )
        assert moved is None, f"Expected the locked symbol to stay at {before.position}"

    def test_order(
        self, schematic: Schematic, *, symbol: Symbol, other: Symbol
    ) -> None:
        """Test ], [, and Bring to front."""
        self.log("Testing the order keys and menu")
        key = Schematic.node_key(symbol)
        other_key = Schematic.node_key(other)
        schematic.select([symbol])
        schematic.press("BracketRight")
        schematic.wait_for_stored(
            lambda s: _z(s, key) > _z(s, other_key), what=f"{symbol.label} in front"
        )
        schematic.press("BracketLeft")
        schematic.wait_for_stored(
            lambda s: _z(s, key) < _z(s, other_key), what=f"{symbol.label} behind"
        )
        schematic.ctx_menu.open_at(*_center(symbol)).click_sub_option(
            "Arrange", "Bring to front"
        )
        schematic.wait_for_stored(
            lambda s: _z(s, key) > _z(s, other_key), what=f"{symbol.label} in front"
        )

    def test_flip(self, schematic: Schematic, *, symbol: Symbol) -> None:
        """Test Shift+H, Shift+V, and Flip horizontal."""
        self.log("Testing the flip keys and menu")
        key = Schematic.node_key(symbol)
        schematic.select([symbol])
        for how in ("Shift+H", "Shift+V", "Flip horizontal"):
            mirrored = _mirrored(schematic.stored(), key)
            if how.startswith("Shift"):
                schematic.press(how)
            else:
                schematic.ctx_menu.open_at(*_center(symbol)).click_sub_option(
                    "Arrange", how
                )

            def flipped(s: sy.Schematic, was: bool = mirrored) -> bool:
                return _mirrored(s, key) is not was

            schematic.wait_for_stored(flipped, what=f"{symbol.label} flipped by {how}")

    def test_reload(
        self,
        schematic: Schematic,
        *,
        name: str,
        member: Symbol,
        locked: Symbol,
        ordered: Symbol,
        behind: Symbol,
    ) -> None:
        """Name the group in the Layers panel, then test that the Console reads the
        group, its name, the lock, the order, and the flip back after a reload, and
        writes none of them over.
        """
        self.log("Testing the edits after a reload")
        group = _groups(schematic.stored())[0].key
        group_name = f"group_{random_name()}"
        layers = schematic.layers
        layers.show()
        self.console.layout.rename_in_place(layers.item(group), group_name)
        before = schematic.wait_for_stored(
            lambda s: _name(s, group) == group_name, what="the group name"
        )
        front, back = Schematic.node_key(ordered), Schematic.node_key(behind)
        assert _z(before, front) > _z(before, back), (
            f"Expected {ordered.label} stored in front of {behind.label}"
        )
        self.console.reload()
        schematic = self.console.pages.open(Schematic, name)
        schematic.enable_edit()

        def drawn_in_front() -> bool | None:
            in_front = _drawn_z(schematic, front) > _drawn_z(schematic, back)
            return True if in_front else None

        if sy.poll(drawn_in_front, timeout=5, interval=0.1) is None:
            raise AssertionError(
                f"Expected {ordered.label} drawn in front of {behind.label} as stored, "
                f"drawn at {_drawn_z(schematic, front)} and "
                f"{_drawn_z(schematic, back)}"
            )
        layers = schematic.layers
        layers.show()
        expect(layers.item(group)).to_contain_text(group_name)

        members = {n.key for n in before.nodes if n.parent == group}
        member.click()
        schematic.wait_for_selection(members | {group})

        menu = schematic.ctx_menu.open_at(*_center(locked))
        assert menu.has_option("Unlock"), "Expected the lock after the reload"
        menu.close()

        key = Schematic.node_key(ordered)
        mirrored = _mirrored(before, key)
        schematic.select([ordered])
        schematic.press("Shift+H")
        schematic.wait_for_stored(
            lambda s: _mirrored(s, key) is not mirrored,
            what=f"{ordered.label} flipped from its stored flip",
        )
        schematic.press("ControlOrMeta+Z")
        after = schematic.wait_for_stored(
            lambda s: _mirrored(s, key) is mirrored, what="the flip undone"
        )
        assert _saved(after) == _saved(before), (
            f"Expected the stored edits to survive the reload: before "
            f"{_saved(before)}, after {_saved(after)}"
        )
