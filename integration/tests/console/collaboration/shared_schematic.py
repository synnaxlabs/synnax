#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from console.case import ConsoleCase
from console.console import Console
from console.schematic import Schematic, Symbol, Valve
from x import random_name

Positions = dict[str, tuple[float, float]]


def _same(drawn: Positions, stored: Positions) -> bool:
    return drawn.keys() == stored.keys() and all(
        abs(x - stored[key][0]) < 0.01 and abs(y - stored[key][1]) < 0.01
        for key, (x, y) in drawn.items()
    )


class SharedSchematicCase(ConsoleCase):
    """A schematic with two valves that is open in several Consoles.

    ``consoles`` and ``schematics`` hold one entry for each Console, in the same order.
    """

    console_count: int = 2
    consoles: list[Console]
    schematics: list[Schematic]
    left: str
    """The key of the left valve."""
    right: str
    """The key of the right valve."""

    def setup(self) -> None:
        super().setup()
        schematic = self.console.pages.create(Schematic, f"shared_{random_name()}")
        self._cleanup_pages.append(schematic.page_name)
        left = schematic.create_symbol(Valve(label="left"))
        left.move(delta_x=-200, delta_y=-60)
        right = schematic.create_symbol(Valve(label="right"))
        right.move(delta_x=200, delta_y=-60)
        self.left = Schematic.node_key(left)
        self.right = Schematic.node_key(right)

        self.consoles = [self.console]
        self.schematics = [schematic]
        for _ in range(self.console_count - 1):
            console = self.open_console()
            self.consoles.append(console)
            self.schematics.append(console.pages.show(Schematic, schematic.page_name))
        self.wait_for_same()

    def valve(self, schematic: Schematic, label: str) -> Symbol:
        """The valve with the label, ready for an edit."""
        schematic.enable_edit()
        return schematic.find_symbol(Valve(label=label))

    def wait_for_same(self) -> Positions:
        """Wait until every Console draws the schematic as the Core stores it.

        :returns: The position that the Consoles draw each node at, by node key.
        """

        def stored() -> Positions:
            nodes = self.schematics[0].stored().nodes
            return {n.key: (n.position.x, n.position.y) for n in nodes}

        drawn: Positions = {}
        for i, schematic in enumerate(self.schematics, start=1):
            drawn = schematic.wait_for_drawn(
                lambda d: _same(d, stored()),
                what=f"Console {i} to draw the stored schematic",
            )
        # The browser rounds what it draws, so only drawn positions compare exactly.
        return drawn

    def wait_for_move(
        self, schematic: Schematic, key: str, *, start: tuple[float, float]
    ) -> tuple[float, float]:
        """Wait until the Console of ``schematic`` draws the node away from ``start``.

        :returns: The position that the Console draws the node at.
        """
        drawn = schematic.wait_for_drawn(
            lambda d: key in d and d[key] != start, what=f"{key} to leave {start}"
        )
        return drawn[key]
