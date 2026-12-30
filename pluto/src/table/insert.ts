// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { direction, id, type location, math } from "@synnaxlabs/x";

import { after } from "@/table/after";
import { Cell } from "@/table/cells";
import { lookOf, setCellLine } from "@/table/format";

const SIZES: Record<direction.Direction, number> = {
  x: table.columnZ.parse({}).size,
  y: table.rowZ.parse({}).size,
};

/** The sides of a column (x) or a row (y) that can be the edge of the table. */
export const ENDS = {
  x: { first: "left", last: "right" },
  y: { first: "top", last: "bottom" },
} as const satisfies Record<direction.Direction, Record<string, location.Outer>>;

export interface InsertOptions {
  /** Where the first new row or column goes. The end when absent. */
  index?: number;
  /** How many to add. */
  count?: number;
  /** The index of the row or column to take the format from. The last when absent. */
  like?: number;
  /** Clears what a new cell does not copy. The content when absent. */
  clear?: (config: Cell.Config) => Cell.Config;
}

/**
 * @returns the config of a new cell that gets a channel. It takes the look of the cell
 * beside it, but not the settings that describe the channel of that cell.
 */
export const clearCopy = (config: Cell.Config): Cell.Config =>
  Cell.clearChannelFacts(Cell.clearContent(config));

// A copy leaves out the mark of a merged cell, so a new row or column joins one only
// when it goes inside it.
const copyCell = (cell: table.Cell, sides: readonly location.Outer[]): table.Cell => ({
  key: id.create(),
  config: cell.config,
  ...lookOf(cell),
  borders: Object.fromEntries(
    sides.flatMap((side) =>
      cell.borders[side] == null ? [] : [[side, cell.borders[side]]],
    ),
  ),
});

const defaultCell = (): table.Cell => ({
  key: id.create(),
  config: Cell.defaultConfig("text"),
  borders: {},
});

// byKey gives each cell of a new row or column the key of the column or row it is in.
const byKey = (
  axis: { key: string }[],
  cells: table.Cell[],
): Record<string, table.Cell> =>
  Object.fromEntries(axis.map(({ key }, i) => [key, cells[i]]));

/** A cell, and the key of the row that holds it. */
interface Place {
  row: string;
  cell: table.Cell;
}

// placesOf returns the cells of the column (x) or the row (y) at an index.
const placesOf = (
  { rows }: table.Table,
  dir: direction.Direction,
  index: number,
): Place[] =>
  dir === "y"
    ? rows[index].cells.map((cell) => ({ row: rows[index].key, cell }))
    : rows.map(({ key, cells }) => ({ row: key, cell: cells[index] }));

// takeLines moves the lines on one side of a table's outer cells to the new cells that
// are now outside them.
const takeLines = (
  from: Place[],
  to: table.Cell[],
  side: location.Outer,
): table.Action[] =>
  from.flatMap(({ row, cell }, i) => {
    const line = cell.borders[side];
    if (line == null) return [];
    to[i].borders[side] = line;
    return setCellLine(row, cell, side);
  });

const add = (
  dir: direction.Direction,
  index: number,
  size: number,
  cells: Record<string, table.Cell> = {},
): table.Action => {
  const payload = {
    index: Math.min(index, math.MAX_UINT32),
    size,
    cells,
    // Fills a row or column that someone else adds before this one arrives.
    cellTemplate: defaultCell(),
  };
  return dir === "y" ? table.addRow(payload) : table.addCol(payload);
};

/**
 * @returns the actions that add columns (x) or rows (y). Each takes the types, the
 * fills, the alignment, and the lines at its two ends from the one it is like, so a
 * line under a header does not repeat. A new first or last one takes over the outer
 * line there. A table with no rows or no columns also gets one.
 */
export const insert = (
  t: table.Table,
  dir: direction.Direction,
  {
    index = math.MAX_UINT32,
    count = 1,
    like,
    clear = Cell.clearContent,
  }: InsertOptions,
): table.Action[] => {
  const other = direction.swap(dir);
  const [items, across] = dir === "y" ? [t.rows, t.columns] : [t.columns, t.rows];
  const { length } = items;
  if (length === 0 || across.length === 0) {
    const added = Array.from({ length: count }, (_, i) =>
      add(dir, index + i, SIZES[dir]),
    );
    return across.length === 0 ? [add(other, 0, SIZES[other]), ...added] : added;
  }
  const source = like ?? length - 1;
  const cleared = placesOf(t, dir, source).map(({ cell }) => ({
    ...cell,
    config: clear(cell.config),
  }));
  const sides = Object.values(ENDS[other]);
  const added = Array.from({ length: count }, () =>
    cleared.map((cell) => copyCell(cell, sides)),
  );
  const { first, last } = ENDS[dir];
  const moved: table.Action[] = [];
  if (index === 0) moved.push(...takeLines(placesOf(t, dir, 0), added[0], first));
  // The last line of a table with one row or column is at its header, so it stays.
  else if (index >= length && length > 1)
    moved.push(...takeLines(placesOf(t, dir, length - 1), added[count - 1], last));
  return [
    ...moved,
    ...added.map((cells, i) =>
      add(dir, index + i, items[source].size, byKey(across, cells)),
    ),
  ];
};

/** The actions that add rows and columns to a table, and the table after them. */
export interface Growth {
  actions: table.Action[];
  grown: table.Table;
}

/**
 * @returns what gives a table at least a number of rows and columns. The new ones go at
 * the end and take the look of the last ones, but not the settings that describe a
 * channel.
 */
export const growTo = (t: table.Table, rows: number, columns: number): Growth => {
  const addedRows =
    rows > t.rows.length
      ? insert(t, "y", { count: rows - t.rows.length, clear: clearCopy })
      : [];
  const taller = after(t, addedRows);
  const addedCols =
    columns > taller.columns.length
      ? insert(taller, "x", {
          count: columns - taller.columns.length,
          clear: clearCopy,
        })
      : [];
  return {
    actions: [...addedRows, ...addedCols],
    grown: after(taller, addedCols),
  };
};
