#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Iterator
from contextlib import contextmanager

from console.schematic import Schematic
from tests.console.collaboration.shared_schematic import SharedSchematicCase


class SchematicDrag(SharedSchematicCase):
    """Edit a schematic in one Console while a person drags a symbol in another."""

    def run(self) -> None:
        self.test_move_during_drag()
        self.test_delete_during_drag()

    @contextmanager
    def drag_left(self, schematic: Schematic) -> Iterator[None]:
        """Drag the left valve down. The body runs halfway, with the button held."""
        x, y = self.valve(schematic, "left").center
        mouse = schematic.page.mouse
        mouse.move(x, y)
        mouse.down()
        mouse.move(x, y + 60, steps=10)
        yield
        mouse.move(x, y + 120, steps=10)
        mouse.up()

    def test_move_during_drag(self) -> None:
        """Test that a move in the second Console does not stop the drag in the first,
        and that one undo takes back the whole drag and nothing else.
        """
        self.log("Testing a move during a drag")
        first, second = self.schematics
        start = self.wait_for_same()

        with self.drag_left(first):
            halfway = self.wait_for_move(second, self.left, start=start[self.left])
            self.valve(second, "right").move(delta_x=0, delta_y=90)
            self.wait_for_move(first, self.right, start=start[self.right])

        second.wait_for_drawn(
            lambda d: d[self.left][1] > halfway[1], what="the drag to go on"
        )
        dropped = self.wait_for_same()
        assert dropped[self.right] != start[self.right], (
            "The drag should keep the move of the right valve"
        )

        first.press("ControlOrMeta+Z")
        self.wait_for_move(second, self.left, start=dropped[self.left])
        assert self.wait_for_same() == {
            self.left: start[self.left],
            self.right: dropped[self.right],
        }, "One undo should take back the whole drag and keep the other move"

    def test_delete_during_drag(self) -> None:
        """Test that a symbol that the second Console deletes does not come back when
        the first Console drops it.
        """
        self.log("Testing a delete during a drag")
        first, second = self.schematics
        start = self.wait_for_same()

        with self.drag_left(first):
            self.wait_for_move(second, self.left, start=start[self.left])
            self.valve(second, "left").delete()
            first.wait_for_drawn(
                lambda d: self.left not in d, what="the deleted valve to go"
            )

        # The Core takes the edits of a Console in order, so once it holds this move it
        # holds all that the drop sent.
        self.valve(first, "right").move(delta_x=0, delta_y=-60)
        self.wait_for_move(second, self.right, start=start[self.right])
        assert self.wait_for_same().keys() == {self.right}, (
            "The deleted valve should stay deleted"
        )
