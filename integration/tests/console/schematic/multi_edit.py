#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re

from playwright.sync_api import expect

import synnax as sy
from console.case import ConsoleCase
from console.schematic import Readout, Schematic, Symbol, Valve
from framework.utils import create_indexed_channel, create_time_index

CHANNEL_NAME = "multi_edit_channel"
INDEX_NAME = "multi_edit_index"

RED = (255, 0, 0)
BLUE = (0, 0, 255)
# A symbol node draws a color in the theme band, which keeps this green as it is.
GREEN = (0, 160, 0)


def expect_stroke(symbol: Symbol, rgb: tuple[int, int, int]) -> None:
    """Wait until the symbol renders its stroke in the given color."""
    r, g, b = rgb
    pattern = re.compile(rf"--pluto-symbol-color:\s*{r},\s*{g},\s*{b},\s*1\b")
    expect(symbol.colored).to_have_attribute("style", pattern)


def expect_color(symbol: Symbol, rgb: tuple[int, int, int]) -> None:
    """Wait until the symbol node strokes its drawing in the given color on screen."""
    r, g, b = rgb
    expect(symbol.stroked).to_have_css("stroke", f"rgb({r}, {g}, {b})")


class MultiEdit(ConsoleCase):
    """Edit the colors and property groups of several selected symbols at once."""

    def select_style(self, schematic: Schematic, symbols: list[Symbol]) -> None:
        """Select the symbols and open the Style tab of their properties."""
        schematic.select(symbols)
        schematic.open_selection_tab("style")

    def setup(self) -> None:
        super().setup()
        self.index = create_time_index(self.client, INDEX_NAME)
        self.channel = create_indexed_channel(
            self.client,
            CHANNEL_NAME,
            data_type=sy.DataType.FLOAT64,
            index_key=self.index.key,
        )

    def open_valves(self) -> None:
        """Write an open state to the channel of the valves. A valve whose channel has
        no data draws shut in the line gray, so only an open valve shows its color.
        """
        keys = [self.index.key, self.channel.key]
        with self.client.open_writer(sy.Timestamp.now(), keys) as writer:
            writer.write({self.index.key: sy.Timestamp.now(), self.channel.key: 1})

    def run(self) -> None:
        schematic = self.console.pages.create(Schematic, "multi_edit_schematic")
        self._cleanup_pages.append(schematic.page_name)

        valve_a = schematic.create_symbol(
            Valve(
                label="multi_edit_valve_a",
                state_channel=CHANNEL_NAME,
                command_channel=CHANNEL_NAME,
            )
        )
        valve_a.move(delta_x=-200, delta_y=-80)
        valve_b = schematic.create_symbol(
            Valve(
                label="multi_edit_valve_b",
                state_channel=CHANNEL_NAME,
                command_channel=CHANNEL_NAME,
            )
        )
        valve_b.move(delta_x=200, delta_y=-80)
        value_a = schematic.create_symbol(
            Readout(label="multi_edit_value_a", channel_name=CHANNEL_NAME)
        )
        value_a.move(delta_x=-200, delta_y=80)
        value_b = schematic.create_symbol(
            Readout(label="multi_edit_value_b", channel_name=CHANNEL_NAME)
        )
        value_b.move(delta_x=200, delta_y=80)
        self.open_valves()

        self.test_groups_follow_selection(
            schematic,
            valve_a=valve_a,
            valve_b=valve_b,
            value_a=value_a,
            value_b=value_b,
        )
        self.test_color_applies_to_selection(
            schematic, valves=[valve_a, valve_b], value=value_a
        )
        self.test_mixed_and_selection_recolor(
            schematic, valve_a=valve_a, valve_b=valve_b, value_a=value_a
        )

    def test_groups_follow_selection(
        self,
        schematic: Schematic,
        *,
        valve_a: Symbol,
        valve_b: Symbol,
        value_a: Symbol,
        value_b: Symbol,
    ) -> None:
        """Test that a control or group shows only when a selected symbol has it. The
        stroke of a value is its main color, so it shows as Color."""
        self.log("Testing that groups follow the selection")
        colors = schematic.colors

        self.select_style(schematic, [valve_a, valve_b])
        expect(colors.field("Color")).to_be_visible()
        expect(colors.field("Stroke")).to_have_count(0)
        expect(colors.field("Fill")).to_have_count(0)
        expect(colors.field("Text")).to_have_count(0)
        expect(schematic.layout.form_section("Symbol size")).to_be_visible()

        self.select_style(schematic, [valve_a, value_a])
        expect(colors.field("Color")).to_be_visible()
        expect(colors.field("Stroke")).to_have_count(0)
        expect(colors.field("Fill")).to_be_visible()
        expect(colors.field("Text")).to_be_visible()

        self.select_style(schematic, [value_a, value_b])
        expect(colors.field("Color")).to_be_visible()
        expect(colors.field("Stroke")).to_have_count(0)
        expect(schematic.layout.form_section("Symbol size")).to_have_count(0)

    def test_color_applies_to_selection(
        self, schematic: Schematic, *, valves: list[Symbol], value: Symbol
    ) -> None:
        """Test that one Color pick recolors the main color of every selected symbol
        and joins the Selection control as one swatch."""
        self.log("Testing one color set on the selection")
        colors = schematic.colors

        self.select_style(schematic, [*valves, value])
        expect(colors.field("Color")).to_have_attribute("placeholder", "Auto")
        expect(colors.selection_swatches()).to_have_count(0)

        colors.set("Color", "ff0000")
        for valve in valves:
            expect_color(valve, RED)
        expect_stroke(value, RED)
        expect(colors.selection_swatches()).to_have_count(1)

    def test_mixed_and_selection_recolor(
        self,
        schematic: Schematic,
        *,
        valve_a: Symbol,
        valve_b: Symbol,
        value_a: Symbol,
    ) -> None:
        """Test that differing colors show Mixed, and that a Selection swatch
        recolors only the symbols that hold its color."""
        self.log("Testing Mixed and a Selection swatch recolor")
        colors = schematic.colors

        self.select_style(schematic, [valve_a, value_a])
        colors.set("Color", "0000ff")
        expect_color(valve_a, BLUE)
        expect_stroke(value_a, BLUE)

        self.select_style(schematic, [valve_a, valve_b, value_a])
        expect(colors.field("Color")).to_have_attribute("placeholder", "Mixed")
        expect(colors.selection_swatches()).to_have_count(2)
        red = colors.selection_colors().index("#ff0000")

        colors.recolor(colors.selection_swatches().nth(red), "00a000")
        expect_color(valve_b, GREEN)
        expect_color(valve_a, BLUE)
        expect_stroke(value_a, BLUE)
