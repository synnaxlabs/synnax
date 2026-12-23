#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from tests.console.collaboration.shared_schematic import SharedSchematicCase


class SchematicUndo(SharedSchematicCase):
    """Move one symbol in each of two Consoles, then undo in each. An undo takes back
    the edit of its own Console and keeps the edit of the other.
    """

    def run(self) -> None:
        first, second = self.schematics
        start = self.wait_for_same()

        self.valve(first, "left").move(delta_x=0, delta_y=120)
        self.wait_for_move(second, self.left, start=start[self.left])
        self.valve(second, "right").move(delta_x=0, delta_y=90)
        self.wait_for_move(first, self.right, start=start[self.right])
        moved = self.wait_for_same()

        # The other Console made the last edit, so an undo of the last edit of all
        # would move the wrong valve.
        first.press("ControlOrMeta+Z")
        self.wait_for_move(second, self.left, start=moved[self.left])
        assert self.wait_for_same() == {
            self.left: start[self.left],
            self.right: moved[self.right],
        }, "The first undo should take back only the move of the left valve"

        second.press("ControlOrMeta+Z")
        self.wait_for_move(first, self.right, start=moved[self.right])
        assert self.wait_for_same() == start, "Both undos should restore the start"
