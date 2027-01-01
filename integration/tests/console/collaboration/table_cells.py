#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from console.case import ConsoleCase
from console.table import Table
from x import random_name


class TableCells(ConsoleCase):
    """Edit the cells of one table in two Consoles."""

    def run(self) -> None:
        first = self.console.pages.create(Table, f"shared_table_{random_name()}")
        self._cleanup_pages.append(first.page_name)
        while first.get_row_count() < 2:
            first.add_row()
        while first.get_column_count() < 2:
            first.add_column()
        second = self.open_console().pages.show(Table, first.page_name)

        self.test_cells_and_undo(first, second)
        self.test_insert_row_while_typing(first, second)

    def expect_cell(
        self, tables: tuple[Table, Table], row: int, col: int, text: str
    ) -> None:
        """Wait until both Consoles show the text in the cell."""
        for table in tables:
            table.expect_cell_text(row, col, text)

    def test_cells_and_undo(self, first: Table, second: Table) -> None:
        """Test that each Console shows the other's text, and that an undo takes back
        only the text of its own Console.
        """
        self.log("Testing an edit in each Console and an undo")
        both = (first, second)
        first.set_cell_text(0, 0, "first")
        self.expect_cell(both, 0, 0, "first")
        second.set_cell_text(1, 1, "second")
        self.expect_cell(both, 1, 1, "second")

        first.select_cell(0, 0)
        first.undo()
        self.expect_cell(both, 0, 0, "")
        self.expect_cell(both, 1, 1, "second")
        first.redo()
        self.expect_cell(both, 0, 0, "first")

    def test_insert_row_while_typing(self, first: Table, second: Table) -> None:
        """Test that text lands in the cell that the person typed in when the other
        Console adds a row above that cell before the person presses Enter.
        """
        self.log("Testing a row added above a cell in edit")
        both = (first, second)
        rows = first.get_row_count()
        second.start_cell_text(1, 0, "ty")
        first.add_row_above(0)
        self.expect_cell(both, 1, 0, "first")
        assert second.get_row_count() == rows + 1
        second.page.keyboard.type("ped")
        second.page.keyboard.press("Enter")

        self.expect_cell(both, 2, 0, "typed")
        self.expect_cell(both, 2, 1, "second")
        self.expect_cell(both, 0, 0, "")
