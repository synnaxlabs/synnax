// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import type { xy } from "@synnaxlabs/x";

import { type Block, blockOf, findCellPosition, layoutOf } from "@/table/layout";

/** Where a cell of a pasted block is, from the top left of the block. */
export interface BlockCell {
  row: number;
  col: number;
}

/** A cell of a pasted block, and the place in the table that it goes to. */
export interface Target<C extends BlockCell> extends xy.XY {
  cell: C;
}

// tile repeats the cells of a block to fill a selection that holds a whole number of
// copies.
const tile = <C extends BlockCell>(cells: C[], { start, end }: Block): C[] => {
  const rows = end.y - start.y + 1;
  const cols = end.x - start.x + 1;
  const height = Math.max(...cells.map(({ row }) => row)) + 1;
  const width = Math.max(...cells.map(({ col }) => col)) + 1;
  if (rows % height !== 0 || cols % width !== 0) return cells;
  const across = cols / width;
  return Array.from({ length: (rows / height) * across }, (_, i) =>
    cells.map((c) => ({
      ...c,
      row: c.row + Math.floor(i / across) * height,
      col: c.col + (i % across) * width,
    })),
  ).flat();
};

/**
 * @returns where the cells of a block go, which can be past the end of the table. They
 * start at the top left of a selected block, and fill it when it holds a whole number
 * of copies. Any other selection takes one copy at the cell selected last. None when no
 * selected cell is in the table.
 */
export const targetsOf = <C extends BlockCell>(
  t: table.Table,
  cells: C[],
  selected: string[],
): Target<C>[] => {
  const layout = layoutOf(t);
  const block = blockOf(layout, selected);
  const start = block?.start ?? findCellPosition(layout, selected.at(-1) ?? "");
  if (start == null) return [];
  return (block == null ? cells : tile(cells, block)).map((cell) => ({
    x: start.x + cell.col,
    y: start.y + cell.row,
    cell,
  }));
};
