#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from playwright.sync_api import Locator

import synnax as sy
from console.case import ConsoleCase
from console.schematic import Schematic, Valve
from x import random_name


def _center(locator: Locator | None) -> tuple[float, float]:
    box = None if locator is None else locator.bounding_box()
    if box is None:
        raise AssertionError("Expected the element to show")
    return box["x"] + box["width"] / 2, box["y"] + box["height"] / 2


def _node(stored: sy.Schematic, key: str) -> sy.schematic.Node:
    node = next((n for n in stored.nodes if n.key == key), None)
    if node is None:
        raise AssertionError(f"No node {key}")
    return node


def _added(stored: sy.Schematic, before: set[str]) -> list[sy.schematic.Node]:
    return [n for n in stored.nodes if n.key not in before]


def _channels(node: sy.schematic.Node) -> tuple[int | None, int | None]:
    """The state and command channels of a symbol's first state."""
    states = getattr(node.config, "states", [])
    if len(states) == 0:
        return None, None
    source = states[0].source
    return getattr(source, "key", None), getattr(source, "command", None)


def _control_hidden(node: sy.schematic.Node) -> bool:
    control = getattr(node.config, "control", None)
    return control is not None and control.hidden


class ChannelsAndClipboard(ConsoleCase):
    """Drop channels on a schematic, copy symbols through the clipboard, a duplicate,
    and an Option-drag, paste properties, then press each copy with control.
    """

    def setup(self) -> None:
        super().setup()
        self.base = f"clipboard_{random_name()}"
        state_index = self.client.channels.create(
            name=f"{self.base}_state_time", is_index=True
        )
        self.state_ch = self.client.channels.create(
            name=f"{self.base}_state",
            data_type=sy.DataType.UINT8,
            index=state_index.key,
        )
        cmd_index = self.client.channels.create(
            name=f"{self.base}_cmd_time", is_index=True
        )
        self.cmd_ch = self.client.channels.create(
            name=f"{self.base}_cmd",
            data_type=sy.DataType.UINT8,
            index=cmd_index.key,
        )
        self.created = [
            state_index.key,
            self.state_ch.key,
            cmd_index.key,
            self.cmd_ch.key,
        ]

    def teardown(self) -> None:
        with self._try_to("delete the channels"):
            self.client.channels.delete(self.created)
        super().teardown()

    def run(self) -> None:
        name = f"{self.base}_a"
        schematic = self.console.pages.create(Schematic, name)
        self._cleanup_pages.append(schematic.page_name)
        valve = schematic.create_symbol(Valve(label="bound"))
        other = schematic.create_symbol(Valve(label="other"))
        other.move(delta_x=220, delta_y=0)
        schematic.connect_symbols(
            source_symbol=valve,
            source_handle="right",
            target_symbol=other,
            target_handle="left",
        )
        key = Schematic.node_key(valve)

        self.test_drop_in_view_mode(schematic)
        self.test_drops(schematic, valve=valve)
        self.test_paste_properties(schematic, source=valve, target=other)
        pasted = self.test_paste(schematic, valve=valve)
        copies = self.test_duplicate(schematic, original=pasted)
        wired = self.test_option_drag(schematic, valve=valve, other=other)
        schematic = self.test_paste_elsewhere(schematic, name=name)
        self.test_press(schematic, keys=[key, pasted, *copies, wired])

    def test_drop_in_view_mode(self, schematic: Schematic) -> None:
        """Test that a channel dropped in view mode makes nothing."""
        self.log("Testing a drop in view mode")
        schematic.disable_edit()
        count = len(schematic.stored().nodes)
        schematic.drag_channel_to_canvas(
            self.state_ch.name, channels=self.console.channels
        )
        made = sy.poll(
            lambda: True if len(schematic.stored().nodes) != count else None,
            timeout=1,
            interval=0.1,
        )
        assert made is None, "Expected a drop in view mode to make nothing"
        schematic.enable_edit()

    def test_drops(self, schematic: Schematic, *, valve: Valve) -> None:
        """Test that the channels bind a valve they drop on, which stays a valve, and
        that a channel dropped on the canvas makes a symbol for it.
        """
        self.log("Testing channel drops")
        key = Schematic.node_key(valve)
        state, cmd = self.state_ch.key, self.cmd_ch.key
        schematic.drag_channel_to_canvas(
            self.cmd_ch.name, channels=self.console.channels, onto=valve
        )
        schematic.wait_for_stored(
            lambda s: _channels(_node(s, key))[1] == cmd, what="the command bound"
        )
        schematic.drag_channel_to_canvas(
            self.state_ch.name, channels=self.console.channels, onto=valve
        )
        stored = schematic.wait_for_stored(
            lambda s: _channels(_node(s, key)) == (state, cmd),
            what="the state and the command bound",
        )
        spec = getattr(_node(stored, key).config, "spec", None)
        assert getattr(spec, "name", None) == "valve", f"Expected a valve, got {spec}"

        before = {n.key for n in stored.nodes}
        schematic.drag_channel_to_canvas(
            self.state_ch.name, channels=self.console.channels
        )
        stored = schematic.wait_for_stored(
            lambda s: len(_added(s, before)) == 1, what="the symbol the drop made"
        )
        made = _added(stored, before)[0].config
        assert made.variant == "value", f"Expected a value, got {made.variant}"
        assert getattr(made, "channel", None) == state, "Expected the state bound"

    def test_paste_properties(
        self, schematic: Schematic, *, source: Valve, target: Valve
    ) -> None:
        """Test that Alt+Ctrl+C and Alt+Ctrl+V paste the control settings of one valve
        onto another, and leave its channels.
        """
        self.log("Testing copy and paste of properties")
        key = Schematic.node_key(target)
        source.set_properties(show_control_chip=False)
        source_key = Schematic.node_key(source)
        schematic.wait_for_stored(
            lambda s: _control_hidden(_node(s, source_key)), what="the control hidden"
        )
        schematic.select([source])
        schematic.press("ControlOrMeta+Alt+C")
        schematic.select([target])
        schematic.press("ControlOrMeta+Alt+V")
        stored = schematic.wait_for_stored(
            lambda s: _control_hidden(_node(s, key)), what="the control setting pasted"
        )
        assert _channels(_node(stored, key)) == (None, None), (
            "Expected a paste of properties to bind no channel"
        )

    def test_paste(self, schematic: Schematic, *, valve: Valve) -> str:
        """Test Ctrl+C and Ctrl+V of a bound valve.

        :returns: The key of the copy.
        """
        self.log("Testing copy and paste")
        key = Schematic.node_key(valve)
        before = {n.key for n in schematic.stored().nodes}
        schematic.select([valve])
        schematic.press("ControlOrMeta+C")
        x, y = _center(schematic.pane_locator)
        schematic.press("ControlOrMeta+V", at=(x - 300, y - 40))
        stored = schematic.wait_for_stored(
            lambda s: len(_added(s, before)) == 1, what="the pasted valve"
        )
        pasted = _added(stored, before)[0]
        want = _channels(_node(stored, key))
        assert _channels(pasted) == want, f"Expected the copy to bind {want}"
        return pasted.key

    def test_duplicate(self, schematic: Schematic, *, original: str) -> list[str]:
        """Test that a second Ctrl+D repeats the move of the first copy.

        :returns: The keys of the two copies.
        """
        self.log("Testing a duplicate that repeats the move")
        schematic.node(original).click()
        schematic.wait_for_selection({original})
        before = {n.key for n in schematic.stored().nodes}
        schematic.press("ControlOrMeta+D")
        stored = schematic.wait_for_stored(
            lambda s: len(_added(s, before)) == 1, what="the first copy"
        )
        first = _added(stored, before)[0].key
        schematic.wait_for_selection({first})
        start = _node(stored, first).position
        x, y = _center(schematic.node(first))
        mouse = schematic.page.mouse
        mouse.move(x, y)
        mouse.down()
        mouse.move(x, y - 50, steps=10)
        mouse.up()
        stored = schematic.wait_for_stored(
            lambda s: _node(s, first).position != start, what="the first copy moved"
        )

        before = {n.key for n in stored.nodes}
        schematic.press("ControlOrMeta+D")
        stored = schematic.wait_for_stored(
            lambda s: len(_added(s, before)) == 1, what="the second copy"
        )
        second = _added(stored, before)[0].key
        a, b, c = (_node(stored, k).position for k in (original, first, second))
        step, again = (b.x - a.x, b.y - a.y), (c.x - b.x, c.y - b.y)
        assert abs(step[0] - again[0]) < 0.5 and abs(step[1] - again[1]) < 0.5, (
            f"Expected the second copy to repeat the move {step}, got {again}"
        )
        return [first, second]

    def test_option_drag(
        self, schematic: Schematic, *, valve: Valve, other: Valve
    ) -> str:
        """Test that an Option-drag leaves a copy at the start that keeps the line.

        :returns: The key of the copy.
        """
        self.log("Testing an Option-drag")
        key, other_key = Schematic.node_key(valve), Schematic.node_key(other)
        stored = schematic.stored()
        before = {n.key for n in stored.nodes}
        start = _node(stored, key).position
        x, y = _center(valve.locator)
        mouse, keyboard = schematic.page.mouse, schematic.page.keyboard
        mouse.move(x, y)
        keyboard.down("Alt")
        mouse.down()
        mouse.move(x, y + 150, steps=10)
        mouse.up()
        keyboard.up("Alt")
        stored = schematic.wait_for_stored(
            lambda s: len(_added(s, before)) == 1 and _node(s, key).position != start,
            what="the copy that an Option-drag leaves",
        )
        copy = _added(stored, before)[0]
        assert copy.position == start, f"Expected the copy at {start}"
        ends = [{e.source.node, e.target.node} for e in stored.edges]
        assert {copy.key, other_key} in ends, "Expected the line to stay on the copy"
        assert not any(key in end for end in ends), "Expected the valve to leave it"
        return copy.key

    def test_paste_elsewhere(self, schematic: Schematic, *, name: str) -> Schematic:
        """Test a paste of the copied valve into a second schematic. Only one schematic
        is open at a time, since a page finds its canvas by the first match.

        :returns: The first schematic, open again.
        """
        self.log("Testing a paste into a second schematic")
        schematic.close()
        second = self.console.pages.create(Schematic, f"{self.base}_b")
        self._cleanup_pages.append(second.page_name)
        second.enable_edit()
        second.press("ControlOrMeta+V", at=_center(second.pane_locator))
        stored = second.wait_for_stored(
            lambda s: len(s.nodes) == 1, what="the valve pasted into it"
        )
        want = (self.state_ch.key, self.cmd_ch.key)
        assert _channels(stored.nodes[0]) == want, f"Expected the copy to bind {want}"
        second.close()
        return self.console.pages.open(Schematic, name)

    def test_press(self, schematic: Schematic, *, keys: list[str]) -> None:
        """Test that a press on each valve, the copies included, writes the command
        channel once. No state comes back, so each press asks which command to send.
        """
        self.log("Testing a press on each valve with control")
        schematic.enable_edit()
        schematic.set_authority(255)
        schematic.acquire_control()
        schematic.disable_edit()

        def writes() -> int:
            return len(self.client.read(sy.TimeRange.MAX, self.cmd_ch.key).to_numpy())

        for count, key in enumerate(keys, start=1):
            schematic.node(key).click()
            commands = schematic.page.get_by_role("dialog", name="Commands")
            commands.get_by_role("menuitem", name="Open", exact=True).click()

            def written(want: int = count) -> bool | None:
                return True if writes() == want else None

            assert sy.poll(written, timeout=5, interval=0.1), (
                f"Expected a press of {key} to write {self.cmd_ch.name}, "
                f"got {writes()} writes for {count} presses"
            )
        schematic.release_control()
