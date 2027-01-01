// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { grid, type xy } from "@synnaxlabs/x";

import { readRows, type RowsReader } from "@/table/readRows";

/** The key, size, and cell keys of a row: what the grid lays out. */
export interface RowLayout {
  key: string;
  size: number;
  cells: string[];
}

/** @returns the layout of each row, without the cell configs. */
export const layoutOf: RowsReader<RowLayout> = readRows(({ key, size, cells }) => ({
  key,
  size,
  cells: cells.map((c) => c.key),
}));

// findCellPosition returns the (x, y) grid coordinates of the cell with the given key
// in the given rows, or null if the cell isn't referenced by any row.
export const findCellPosition = (rows: RowLayout[], cellKey: string): xy.XY | null => {
  for (let y = 0; y < rows.length; y++) {
    const x = rows[y].cells.indexOf(cellKey);
    if (x !== -1) return { x, y };
  }
  return null;
};

// nextCellPosition returns the position one cell forward (1) or backward (-1), row by
// row, or null past the first or the last cell of the table.
export const nextCellPosition = (
  rows: RowLayout[],
  { x, y }: xy.XY,
  dir: 1 | -1,
): xy.XY | null => {
  const width = rows[0].cells.length;
  const next = y * width + x + dir;
  if (next < 0 || next >= rows.length * width) return null;
  return { x: next % width, y: Math.floor(next / width) };
};

// cellsInRegion returns the keys of the cells in the rectangle from start to end, both
// included. It leaves out the part that is outside the table.
export const cellsInRegion = (rows: RowLayout[], start: xy.XY, end: xy.XY): string[] =>
  grid
    .region(start, end)
    .map(({ x, y }) => rows[y]?.cells[x])
    .filter((cellKey) => cellKey != null);

/** A block of cells, from its top left to its bottom right. */
export interface Block {
  start: xy.XY;
  end: xy.XY;
}

/** @returns the least block that holds the places. There is at least one place. */
export const boundsOf = (at: xy.XY[]): Block => {
  const xs = at.map(({ x }) => x);
  const ys = at.map(({ y }) => y);
  return {
    start: { x: Math.min(...xs), y: Math.min(...ys) },
    end: { x: Math.max(...xs), y: Math.max(...ys) },
  };
};

/** @returns how many cells a block has. */
export const countOf = ({ start, end }: Block): number =>
  (end.x - start.x + 1) * (end.y - start.y + 1);

/** @returns the block that the cells fill, or null when they do not fill one. */
export const blockOf = (rows: RowLayout[], cellKeys: string[]): Block | null => {
  if (cellKeys.length === 0) return null;
  const keys = new Set(cellKeys);
  const at = rows.flatMap(({ cells }, y) =>
    cells.flatMap((key, x) => (keys.has(key) ? [{ x, y }] : [])),
  );
  if (at.length === 0) return null;
  const block = boundsOf(at);
  return countOf(block) === at.length ? block : null;
};

/** The indices of some rows and columns. */
export interface Indices {
  rows: number[];
  columns: number[];
}

/** The rows and columns that some cells are in. */
export interface Coverage {
  /** The ones with one of the cells or more. */
  touched: Indices;
  /** The ones with no other cell. */
  whole: Indices;
}

/** @returns the rows and columns that the cells are in. */
export const coverageOf = (rows: RowLayout[], cellKeys: string[]): Coverage => {
  const keys = new Set(cellKeys);
  const coverage: Coverage = {
    touched: { rows: [], columns: [] },
    whole: { rows: [], columns: [] },
  };
  if (keys.size === 0) return coverage;
  const add = (axis: keyof Indices, index: number, cells: string[]) => {
    const count = cells.filter((key) => keys.has(key)).length;
    if (count === 0) return;
    coverage.touched[axis].push(index);
    if (count === cells.length) coverage.whole[axis].push(index);
  };
  for (const [y, { cells }] of rows.entries()) add("rows", y, cells);
  for (const x of rows[0]?.cells.keys() ?? [])
    add(
      "columns",
      x,
      rows.map(({ cells }) => cells[x]),
    );
  return coverage;
};
