#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from console.schematic import Schematic, Valve
from tests.console.collaboration.shared_schematic import SharedSchematicCase


class SchematicThreeConsoles(SharedSchematicCase):
    """Edit a schematic in two Consoles while a third only watches. The third draws each
    edit live, draws the same schematic after a reload, and then stays live.
    """

    console_count = 3

    def run(self) -> None:
        first, second, watcher = self.schematics
        start = self.wait_for_same()

        self.valve(first, "left").move(delta_x=0, delta_y=120)
        self.wait_for_move(watcher, self.left, start=start[self.left])
        self.valve(second, "right").move(delta_x=0, delta_y=90)
        self.wait_for_move(watcher, self.right, start=start[self.right])

        added = Schematic.node_key(second.create_symbol(Valve(label="added")))
        watcher.wait_for_drawn(lambda d: added in d, what="the added valve")
        self.valve(first, "right").delete()
        watcher.wait_for_drawn(
            lambda d: self.right not in d, what="the deleted valve to go"
        )
        edited = self.wait_for_same()
        assert edited.keys() == {self.left, added}

        self.consoles[2].reload(saved=True)
        watcher = self.consoles[2].pages.show(Schematic, first.page_name)
        self.schematics[2] = watcher
        assert self.wait_for_same() == edited, "A reload should change nothing"

        self.valve(first, "left").move(delta_x=60, delta_y=0)
        self.wait_for_move(watcher, self.left, start=edited[self.left])
        self.wait_for_same()
