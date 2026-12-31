#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from console.case import ConsoleCase
from console.schematic import Schematic, Valve

TOLERANCE = 1.0


class Alignment(ConsoleCase):
    """Arrange two symbols with the buttons of the Arrange tab. The Console specs check
    each button."""

    def run(self) -> None:
        schematic = self.console.pages.create(Schematic, "alignment_schematic")
        self._cleanup_pages.append(schematic.page_name)
        upper = schematic.create_symbol(Valve(label="alignment_upper"))
        upper.move(delta_x=-90, delta_y=-120)
        lower = schematic.create_symbol(Valve(label="alignment_lower"))
        lower.move(delta_x=60, delta_y=60)
        a, b = schematic.node_key(upper), schematic.node_key(lower)

        self.log("Align left")
        before = schematic.drawn()
        schematic.arrange([upper, lower], "Align symbols left")
        left = min(before[a][0], before[b][0])
        schematic.wait_for_drawn(
            lambda at: all(abs(at[key][0] - left) <= TOLERANCE for key in (a, b)),
            what="both symbols at the left edge of the leftmost one",
        )

        self.log("Rotate the selection clockwise")
        schematic.arrange([upper, lower], "Rotate selection clockwise")
        schematic.wait_for_drawn(
            lambda at: abs(at[a][1] - at[b][1]) <= TOLERANCE and at[a][0] > at[b][0],
            what="the upper symbol right of the lower one",
        )
        schematic.screenshot()
