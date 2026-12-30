// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";

import { type Block, blockOf, findCellPosition, layoutOf } from "@/table/layout";
import { Merge } from "@/table/merge";

/** Where a cell of a pasted block is, from the top left of the block. */
export interface BlockCell {
  row: number;
  col: number;
}

/** A cell of a pasted block, and the place in the table that it goes to. */
export interface Target<C extends BlockCell> extends xy.XY {
  cell: C;
  /** Which copy of the block the cell is in. */
  copy: number;
}

// tile returns how far each copy of a block goes from the first one, to fill a
// selection that holds a whole number of copies.
const tile = (cells: BlockCell[], { start, end }: Block): xy.XY[] => {
  const rows = end.y - start.y + 1;
  const cols = end.x - start.x + 1;
  const height = Math.max(...cells.map(({ row }) => row)) + 1;
  const width = Math.max(...cells.map(({ col }) => col)) + 1;
  if (rows % height !== 0 || cols % width !== 0) return [xy.ZERO];
  const across = cols / width;
  return Array.from({ length: (rows / height) * across }, (_, i) => ({
    x: (i % across) * width,
    y: Math.floor(i / across) * height,
  }));
};

/**
 * @returns where the cells of a block go, which can be past the end of the table. They
 * start at the top left of a selected block, and fill it when it holds a whole number
 * of copies. Any other selection takes one copy at the cell selected last. A single
 * cell goes to no cell that a merged cell covers, so the merged cell stays. None when
 * no selected cell is in the table.
 */
export const targetsOf = <C extends BlockCell>(
  t: table.Table,
  cells: C[],
  selected: string[],
): Target<C>[] => {
  const layout = layoutOf(t);
  const merges = Merge.mergesOf(t);
  const block = blockOf(layout, selected);
  const last = Merge.firstOf(merges, selected.at(-1) ?? "");
  const start = block?.start ?? findCellPosition(layout, last);
  if (start == null) return [];
  const targets = (block == null ? [xy.ZERO] : tile(cells, block)).flatMap((by, copy) =>
    cells.map((cell) => ({
      x: start.x + by.x + cell.col,
      y: start.y + by.y + cell.row,
      cell,
      copy,
    })),
  );
  if (cells.length > 1) return targets;
  return targets.filter(
    ({ x, y }) => !Merge.isCovered(merges, layout[y]?.cells[x] ?? ""),
  );
};
