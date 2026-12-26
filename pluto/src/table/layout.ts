// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { grid, type xy } from "@synnaxlabs/x";

/** The key, size, and cell keys of a row: what the grid lays out. */
export interface RowLayout {
  key: string;
  size: number;
  cells: string[];
}

/**
 * @returns the rows, without the cells that have no column. An undo can bring a row back
 * after another client removed a column, so a row can hold more cells than the table has
 * columns.
 */
export const placedRows = ({
  rows,
  columns,
}: Pick<table.Table, "rows" | "columns">): table.Row[] =>
  rows.map((row) =>
    row.cells.length <= columns.length
      ? row
      : { ...row, cells: row.cells.slice(0, columns.length) },
  );

/** @returns the layout of each row, without the cell configs. */
export const layoutOf = (t: Pick<table.Table, "rows" | "columns">): RowLayout[] =>
  placedRows(t).map(({ key, size, cells }) => ({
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

// nextCellPosition returns the (x, y) grid coordinates of the cell one step forward
// (dir=1) or backward (dir=-1) from pos in row-major order. At a row's end (forward)
// the position wraps to the start of the next row; (backward) to the end of the
// previous row. Returns null when the move would step past the first or last cell of
// the table, when pos's row is out of range, or when the resulting row has no cells
// (e.g. a ragged asymmetric state).
export const nextCellPosition = (
  rows: RowLayout[],
  pos: xy.XY,
  dir: 1 | -1,
): xy.XY | null => {
  if (rows[pos.y] == null) return null;
  const x = pos.x + dir;
  if (x >= 0 && x < rows[pos.y].cells.length) return { x, y: pos.y };
  const y = pos.y + dir;
  if (y < 0 || y >= rows.length) return null;
  const row = rows[y];
  if (row.cells.length === 0) return null;
  return { x: dir === 1 ? 0 : row.cells.length - 1, y };
};

// cellsInRegion returns the cell keys inside the inclusive axis-aligned rectangle
// defined by start and end. Rows or row slots outside the rectangle are skipped
// silently; ragged rows produce a sparse region.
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

/** @returns the block that the cells fill, or null when they do not fill one. */
export const blockOf = (rows: RowLayout[], cellKeys: string[]): Block | null => {
  const keys = new Set(cellKeys);
  const at = rows.flatMap(({ cells }, y) =>
    cells.flatMap((key, x) => (keys.has(key) ? [{ x, y }] : [])),
  );
  if (at.length === 0) return null;
  const xs = at.map(({ x }) => x);
  const start = { x: Math.min(...xs), y: at[0].y };
  const end = { x: Math.max(...xs), y: at[at.length - 1].y };
  const size = (end.x - start.x + 1) * (end.y - start.y + 1);
  return size === at.length ? { start, end } : null;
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
  const add = (axis: keyof Indices, index: number, lane: (string | undefined)[]) => {
    const count = lane.filter((key) => key != null && keys.has(key)).length;
    if (count === 0) return;
    coverage.touched[axis].push(index);
    if (count === lane.length) coverage.whole[axis].push(index);
  };
  rows.forEach(({ cells }, y) => add("rows", y, cells));
  const width = Math.max(0, ...rows.map(({ cells }) => cells.length));
  for (let x = 0; x < width; x++)
    add(
      "columns",
      x,
      rows.map(({ cells }) => cells[x]),
    );
  return coverage;
};
