// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, table } from "@synnaxlabs/client";
import { deep, type direction, type location } from "@synnaxlabs/x";

import { readRows, type RowsReader } from "@/table/readRows";

/** The fill, the lines, and the alignment of a cell. */
export interface CellFormat extends Pick<
  table.Cell,
  "key" | "fillColor" | "borders" | "align"
> {}

/** A row of a table, with the format of each cell. */
export interface RowFormat extends Pick<table.Row, "key"> {
  cells: CellFormat[];
}

/** @returns the format of each cell, without the cell configs. */
export const formatOf: RowsReader<RowFormat> = readRows(({ key, cells }) => ({
  key,
  cells: cells.map(({ key, fillColor, borders, align }) => ({
    key,
    fillColor,
    borders,
    align,
  })),
}));

const write = (path: string[], key: string, value: unknown): table.Action =>
  value === undefined
    ? table.remove({ path, key })
    : table.set({ path: [...path, key], value });

/** @returns the actions that give a cell a fill. Undefined clears it. */
export const setCellFillColor = (
  row: string,
  cell: CellFormat,
  fill?: color.Ref,
): table.Action[] =>
  deep.equal(cell.fillColor, fill)
    ? []
    : [write(["rows", row, "cells", cell.key], "fillColor", fill)];

/** @returns the actions that align the content of a cell. Undefined clears it. */
export const setCellAlign = (
  row: string,
  cell: CellFormat,
  align?: location.XY,
): table.Action[] =>
  deep.equal(cell.align, align)
    ? []
    : [write(["rows", row, "cells", cell.key], "align", align)];

/** @returns the actions that give one side of a cell a line. Undefined clears it. */
export const setCellLine = (
  row: string,
  cell: CellFormat,
  side: location.Outer,
  line?: table.Line,
): table.Action[] =>
  deep.equal(cell.borders[side], line)
    ? []
    : [write(["rows", row, "cells", cell.key, "borders"], side, line)];

/** @returns the action that sets when a table shows its gridlines. */
export const setGridlines = (gridlines: table.Gridlines): table.Action =>
  write([], "gridlines", gridlines);

/**
 * @returns the action that keeps the first columns (x) or rows (y) in view, up to the
 * one with the key. Undefined lets all of them scroll.
 */
export const setFrozen = (dir: direction.Direction, key?: string): table.Action =>
  write([], dir === "x" ? "frozenColumn" : "frozenRow", key);

/** @returns the actions that give cells a fill. Undefined clears it. */
export const setFillColor = (
  rows: RowFormat[],
  cellKeys: string[],
  fill?: color.Ref,
): table.Action[] => {
  const keys = new Set(cellKeys);
  return rows.flatMap(({ key, cells }) =>
    cells.flatMap((cell) =>
      keys.has(cell.key) ? setCellFillColor(key, cell, fill) : [],
    ),
  );
};
