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
}

const copyCell = (
  { config, fillColor, borders }: table.Cell,
  sides: location.Outer[],
): table.Cell => ({
  key: id.create(),
  config: Cell.clearContent(config),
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

/**
 * @returns the actions that add rows. Each takes the types, the fills, and the left and
 * right lines of the row it is like, so a line under a header does not repeat. A row
 * added at the end of the table takes over its bottom line.
 */
export const addRows = (
  { rows, columns }: table.Table,
  { index, count = 1, like }: InsertOptions,
): table.Action[] => {
  const source = rows.at(like ?? -1);
  if (source == null || columns.length === 0)
    return Array.from({ length: count }, () =>
      table.addRow({
        index: index ?? math.MAX_UINT32,
        size: BASE_ROW_SIZE,
        cellTemplate: defaultCell(),
      }),
    );
  const at = index ?? rows.length;
  const added = Array.from({ length: count }, () =>
    source.cells.map((cell) => copyCell(cell, ["left", "right"])),
  );
  const moved: table.Action[] = [];
  const last = rows.at(-1);
  // The bottom line of a table with one row is under its header, so it stays there.
  if (at >= rows.length && rows.length > 1 && last != null)
    last.cells.forEach((cell, x) => {
      const { bottom } = cell.borders;
      const end = added.at(-1)?.[x];
      if (bottom == null || end == null) return;
      end.borders.bottom = bottom;
      moved.push(...setCellLine(last.key, cell, "bottom"));
    });
  return [
    ...moved,
    ...added.map((cells, i) =>
      table.addRow({ index: at + i, size: source.size, cells }),
    ),
  ];
};

/**
 * @returns the actions that add columns. Each takes the types, the fills, and the top
 * and bottom lines of the column it is like. A column added at the end of the table
 * takes over its right line.
 */
export const addCols = (
  { rows, columns }: table.Table,
  { index, count = 1, like = columns.length - 1 }: InsertOptions,
): table.Action[] => {
  const source = columns.at(like);
  if (source == null || rows.length === 0)
    return Array.from({ length: count }, () =>
      table.addCol({
        index: index ?? math.MAX_UINT32,
        size: BASE_COL_SIZE,
        cellTemplate: defaultCell(),
      }),
    );
  const at = index ?? columns.length;
  const added = Array.from({ length: count }, () =>
    rows.map(({ cells }) =>
      cells[like] == null ? defaultCell() : copyCell(cells[like], ["top", "bottom"]),
    ),
  );
  const moved: table.Action[] = [];
  // The right line of a table with one column is beside its header, so it stays there.
  if (at >= columns.length && columns.length > 1)
    rows.forEach(({ key, cells }, y) => {
      const cell = cells.at(-1);
      const right = cell?.borders.right;
      const end = added.at(-1)?.[y];
      if (cell == null || right == null || end == null) return;
      end.borders.right = right;
      moved.push(...setCellLine(key, cell, "right"));
    });
  return [
    ...moved,
    ...added.map((cells, i) =>
      table.addCol({ index: at + i, size: source.size, cells }),
    ),
  ];
};
