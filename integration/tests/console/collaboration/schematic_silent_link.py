#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from tests.console.collaboration.shared_schematic import SharedSchematicCase


class SchematicSilentLink(SharedSchematicCase):
    """Edit a schematic in two Consoles while the link of one of them carries nothing,
    as a network does when it drops out for a moment and comes back.
    """

    proxied = True

    def teardown(self) -> None:
        for proxy in self.proxies:
            proxy.resume()
        super().teardown()

    def run(self) -> None:
        first, second = self.schematics
        start = self.wait_for_same()
        link = self.proxies[1]

        self.log("Testing edits on both sides of a silent link")
        link.stall()
        self.valve(second, "left").move(delta_x=0, delta_y=120)
        self.valve(second, "right").move(delta_x=0, delta_y=90)
        own = second.drawn()
        assert own[self.left] != start[self.left], (
            "The Console should draw its own move before the Core answers"
        )
        assert own[self.right] != start[self.right], (
            "The Console should draw its second move before the Core answers"
        )
        assert first.drawn() == start, "The moves should not cross the silent link"
        # Both people move the left valve, and this move reaches the Core first.
        self.valve(first, "left").move(delta_x=-60, delta_y=0)

        self.log("Testing that both Consoles agree once the link is back")
        link.resume()
        self.wait_for_move(first, self.right, start=start[self.right])
        # The Core applies moves in the order that they arrive, so the held one wins.
        first.wait_for_drawn(
            lambda d: d[self.left] == own[self.left], what="the last move to win"
        )
        assert self.wait_for_same() == own, (
            "Both moves of the silent Console should land"
        )

        self.log("Testing an undo after the link is back")
        second.press("ControlOrMeta+Z")
        self.wait_for_move(first, self.right, start=own[self.right])
        assert self.wait_for_same() == {
            self.left: own[self.left],
            self.right: start[self.right],
        }, "The undo should take back only the last move of its Console"
