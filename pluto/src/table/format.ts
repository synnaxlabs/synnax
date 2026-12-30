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

// The format that a cell does not share with the cells beside it. A paste, a fill, a
// new row or column, and a merged cell all carry these fields.
const LOOK_FIELDS = ["fillColor", "align"] as const;

/** The format of a cell without its lines. */
export interface Look extends Pick<table.Cell, (typeof LOOK_FIELDS)[number]> {}

/** @returns the look of a cell, without the rest of it. */
export const lookOf = (cell: Look): Look =>
  Object.fromEntries(LOOK_FIELDS.map((field) => [field, cell[field]]));

type Field = keyof Look | "merge";

const setCellField = <F extends Field>(
  row: string,
  cell: Pick<table.Cell, "key" | F>,
  field: F,
  value?: table.Cell[F],
): table.Action[] =>
  deep.equal<unknown>(cell[field], value)
    ? []
    : [write(["rows", row, "cells", cell.key], field, value)];

/** @returns the actions that give a cell a fill. Undefined clears it. */
export const setCellFillColor = (
  row: string,
  cell: CellFormat,
  fill?: color.Ref,
): table.Action[] => setCellField(row, cell, "fillColor", fill);

/** @returns the actions that align the content of a cell. Undefined clears it. */
export const setCellAlign = (
  row: string,
  cell: CellFormat,
  align?: location.XY,
): table.Action[] => setCellField(row, cell, "align", align);

/** @returns the actions that give a cell the look of another. */
export const setCellLook = (
  row: string,
  cell: Look & Pick<table.Cell, "key">,
  look: Look,
): table.Action[] =>
  LOOK_FIELDS.flatMap((field) => setCellField(row, cell, field, look[field]));

/**
 * @returns the actions that make a cell part of a merged cell. Undefined takes it out.
 */
export const setCellMerge = (
  row: string,
  cell: Pick<table.Cell, "key" | "merge">,
  mark?: string,
): table.Action[] => setCellField(row, cell, "merge", mark);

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
