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

/** The size of a row in a table with none to copy. */
export const BASE_ROW_SIZE = table.rowZ.parse({}).size;
/** The size of a column in a table with none to copy. */
export const BASE_COL_SIZE = table.columnZ.parse({}).size;

export interface InsertOptions {
  /** Where the first new row or column goes. The end when absent. */
  index?: number;
  /** How many to add. */
  count?: number;
  /** The index of the row or column to take the format from. The last when absent. */
  like?: number;
  /**
   * Returns the config of a cell, from the index of its new row or column among those
   * added and its place in it. When absent, a cell takes the type of the one it is
   * like, with no content.
   */
  configOf?: (added: number, at: number) => table.CellConfig;
}

const copyCell = (
  { config, fillColor, borders }: table.Cell,
  sides: location.Outer[],
  next: table.CellConfig = Cell.clearContent(config),
): table.Cell => ({
  key: id.create(),
  config: next,
  fillColor,
  borders: Object.fromEntries(
    sides.flatMap((side) => (borders[side] == null ? [] : [[side, borders[side]]])),
  ),
});

const defaultCell = (
  config: table.CellConfig = Cell.defaultConfig("text"),
): table.Cell => ({
  key: id.create(),
  config,
  borders: {},
});

// takeLines moves the lines on one side of a table's outer cells to the new cells that
// are now outside them.
const takeLines = (
  from: { row: string; cell?: table.Cell }[],
  to: table.Cell[],
  side: location.Outer,
): table.Action[] =>
  from.flatMap(({ row, cell }, i) => {
    const line = cell?.borders[side];
    if (cell == null || line == null || to[i] == null) return [];
    to[i].borders[side] = line;
    return setCellLine(row, cell, side);
  });

/**
 * @returns the actions that add rows. Each takes the types, the fills, and the left and
 * right lines of the row it is like, so a line under a header does not repeat. A row
 * added at the top or the end of the table takes over its outer line.
 */
export const addRows = (
  { rows, columns }: table.Table,
  { index = math.MAX_UINT32, count = 1, like, configOf }: InsertOptions,
): table.Action[] => {
  const source = rows.at(like ?? -1);
  if (columns.length === 0 || (source == null && configOf == null))
    return Array.from({ length: count }, () =>
      table.addRow({ index, size: BASE_ROW_SIZE, cellTemplate: defaultCell() }),
    );
  const added = Array.from({ length: count }, (_, i) =>
    columns.map((_, x) => {
      const cell = source?.cells[x];
      const config = configOf?.(i, x);
      return cell == null
        ? defaultCell(config)
        : copyCell(cell, ["left", "right"], config);
    }),
  );
  const cellsOf = ({ key, cells }: table.Row) =>
    cells.map((cell) => ({ row: key, cell }));
  const moved: table.Action[] = [];
  if (index === 0 && rows.length > 0)
    moved.push(...takeLines(cellsOf(rows[0]), added[0], "top"));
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
        size: source?.size ?? BASE_ROW_SIZE,
        cells,
        // Fills a column that someone else adds before this row arrives.
        cellTemplate: defaultCell(),
      }),
    ),
  ];
};

/**
 * @returns the actions that add columns. Each takes the types, the fills, and the top
 * and bottom lines of the column it is like. A column added at the start or the end of
 * the table takes over its outer line.
 */
export const addCols = (
  { rows, columns }: table.Table,
  {
    index = math.MAX_UINT32,
    count = 1,
    like = columns.length - 1,
    configOf,
  }: InsertOptions,
): table.Action[] => {
  const source = columns.at(like);
  if (rows.length === 0 || (source == null && configOf == null))
    return Array.from({ length: count }, () =>
      table.addCol({ index, size: BASE_COL_SIZE, cellTemplate: defaultCell() }),
    );
  const added = Array.from({ length: count }, (_, i) =>
    rows.map(({ cells }, y) => {
      const config = configOf?.(i, y);
      return cells[like] == null
        ? defaultCell(config)
        : copyCell(cells[like], ["top", "bottom"], config);
    }),
  );
  const cellsOf = (x: number) =>
    rows.map(({ key, cells }) => ({ row: key, cell: cells.at(x) }));
  const moved: table.Action[] = [];
  if (index === 0) moved.push(...takeLines(cellsOf(0), added[0], "left"));
  // The right line of a table with one column is beside its header, so it stays there.
  else if (index >= columns.length && columns.length > 1)
    moved.push(...takeLines(cellsOf(-1), added[count - 1], "right"));
  return [
    ...moved,
    ...added.map((cells, i) =>
      table.addCol({
        index: Math.min(index + i, math.MAX_UINT32),
        size: source?.size ?? BASE_COL_SIZE,
        cells,
        // Fills a row that someone else adds before this column arrives.
        cellTemplate: defaultCell(),
      }),
    ),
  ];
};
