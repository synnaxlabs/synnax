// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { id, type location, math } from "@synnaxlabs/x";

import { Cell } from "@/table/cells";
import { setCellLine } from "@/table/format";

const BASE_ROW_SIZE = table.rowZ.parse({}).size;
const BASE_COL_SIZE = table.columnZ.parse({}).size;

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

const copyCell = (
  { config, fillColor, borders }: table.Cell,
  sides: location.Outer[],
): table.Cell => ({
  key: id.create(),
  config,
  fillColor,
  borders: Object.fromEntries(
    sides.flatMap((side) => (borders[side] == null ? [] : [[side, borders[side]]])),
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

// takeLines moves the lines on one side of a table's outer cells to the new cells that
// are now outside them.
const takeLines = (
  from: { row: string; cell: table.Cell }[],
  to: table.Cell[],
  side: location.Outer,
): table.Action[] =>
  from.flatMap(({ row, cell }, i) => {
    const line = cell.borders[side];
    if (line == null) return [];
    to[i].borders[side] = line;
    return setCellLine(row, cell, side);
  });

// firstCol and firstRow return the action that gives a table its first column or row.
const firstCol = (): table.Action =>
  table.addCol({ index: 0, size: BASE_COL_SIZE, cellTemplate: defaultCell() });
const firstRow = (): table.Action =>
  table.addRow({ index: 0, size: BASE_ROW_SIZE, cellTemplate: defaultCell() });

/** The actions that add rows and columns to a table, and the table after them. */
export interface Growth {
  actions: table.Action[];
  grown: table.Table;
}

/**
 * @returns the actions that add rows. Each takes the types, the fills, and the left and
 * right lines of the row it is like, so a line under a header does not repeat. A row
 * added at the top or the end of the table takes over its outer line. A table with no
 * columns also gets one.
 */
export const addRows = (
  { rows, columns }: table.Table,
  {
    index = math.MAX_UINT32,
    count = 1,
    like,
    clear = Cell.clearContent,
  }: InsertOptions,
): table.Action[] => {
  const source = rows.at(like ?? -1);
  if (source == null || columns.length === 0) {
    const added = Array.from({ length: count }, () =>
      table.addRow({ index, size: BASE_ROW_SIZE, cellTemplate: defaultCell() }),
    );
    return columns.length === 0 ? [firstCol(), ...added] : added;
  }
  const cleared = source.cells.map((c) => ({ ...c, config: clear(c.config) }));
  const added = Array.from({ length: count }, () =>
    cleared.map((cell) => copyCell(cell, ["left", "right"])),
  );
  const cellsOf = ({ key, cells }: table.Row) =>
    cells.map((cell) => ({ row: key, cell }));
  const moved: table.Action[] = [];
  if (index === 0) moved.push(...takeLines(cellsOf(rows[0]), added[0], "top"));
  // The bottom line of a table with one row is under its header, so it stays there.
  else if (index >= rows.length && rows.length > 1)
    moved.push(
      ...takeLines(cellsOf(rows[rows.length - 1]), added[count - 1], "bottom"),
    );
  return [
    ...moved,
    ...added.map((cells, i) =>
      table.addRow({
        index: Math.min(index + i, math.MAX_UINT32),
        size: source.size,
        cells: byKey(columns, cells),
        // Fills a column that someone else adds before this row arrives.
        cellTemplate: defaultCell(),
      }),
    ),
  ];
};

/**
 * @returns the actions that add columns. Each takes the types, the fills, and the top
 * and bottom lines of the column it is like. A column added at the start or the end of
 * the table takes over its outer line. A table with no rows also gets one.
 */
export const addCols = (
  { rows, columns }: table.Table,
  {
    index = math.MAX_UINT32,
    count = 1,
    like = columns.length - 1,
    clear = Cell.clearContent,
  }: InsertOptions,
): table.Action[] => {
  const source = columns.at(like);
  if (source == null || rows.length === 0) {
    const added = Array.from({ length: count }, () =>
      table.addCol({ index, size: BASE_COL_SIZE, cellTemplate: defaultCell() }),
    );
    return rows.length === 0 ? [firstRow(), ...added] : added;
  }
  const cleared = rows.map(({ cells: { [like]: c } }) => ({
    ...c,
    config: clear(c.config),
  }));
  const added = Array.from({ length: count }, () =>
    cleared.map((cell) => copyCell(cell, ["top", "bottom"])),
  );
  const cellsOf = (x: number) =>
    rows.map(({ key, cells }) => ({ row: key, cell: cells[x] }));
  const moved: table.Action[] = [];
  if (index === 0) moved.push(...takeLines(cellsOf(0), added[0], "left"));
  // The right line of a table with one column is beside its header, so it stays there.
  else if (index >= columns.length && columns.length > 1)
    moved.push(...takeLines(cellsOf(columns.length - 1), added[count - 1], "right"));
  return [
    ...moved,
    ...added.map((cells, i) =>
      table.addCol({
        index: Math.min(index + i, math.MAX_UINT32),
        size: source.size,
        cells: byKey(rows, cells),
        // Fills a row that someone else adds before this column arrives.
        cellTemplate: defaultCell(),
      }),
    ),
  ];
};

/**
 * @returns what gives a table at least a number of rows and columns. The new ones go at
 * the end and take the look of the last ones, but not the settings that describe a
 * channel.
 */
export const growTo = (t: table.Table, rows: number, columns: number): Growth => {
  const addedRows =
    rows > t.rows.length
      ? addRows(t, { count: rows - t.rows.length, clear: clearCopy })
      : [];
  const taller = table.reduceAll(t, addedRows).next;
  const addedCols =
    columns > taller.columns.length
      ? addCols(taller, { count: columns - taller.columns.length, clear: clearCopy })
      : [];
  return {
    actions: [...addedRows, ...addedCols],
    grown: table.reduceAll(taller, addedCols).next,
  };
};
