// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { math, type xy } from "@synnaxlabs/x";

/** A row or a column. */
export interface Sized {
  key: string;
  size: number;
}

/** The sizes of the rows and columns of a table, in px. */
export interface Sizes {
  rowSizes: number[];
  colSizes: number[];
}

/** @returns how far the row or column at an index is from the first one, in px. */
export const offsetOf = (sizes: number[], index: number): number =>
  math.sum(sizes.slice(0, index));

/** @returns the place of the cells from start to end, from the first cell, in px. */
export const rectOf = (
  { rowSizes, colSizes }: Sizes,
  start: xy.XY,
  end: xy.XY = start,
): Record<"left" | "top" | "width" | "height", number> => {
  const left = offsetOf(colSizes, start.x);
  const top = offsetOf(rowSizes, start.y);
  return {
    left,
    top,
    width: offsetOf(colSizes, end.x + 1) - left,
    height: offsetOf(rowSizes, end.y + 1) - top,
  };
};

/** The width in px that a cell in a column needs. */
export interface Need {
  /** The index of the column. */
  x: number;
  width: number;
}

/** @returns the actions that widen each column to what its cells need. */
export const widen = (columns: table.Column[], needs: Need[]): table.Action[] => {
  const widths = columns.map(({ size }) => size);
  for (const { x, width } of needs) widths[x] = Math.max(widths[x], width);
  return columns.flatMap(({ key, size }, x) =>
    widths[x] > size ? [table.resizeCol({ key, size: widths[x] })] : [],
  );
};

/**
 * Scales a group of rows or columns so that they keep their proportions.
 * @param start - The group, with its sizes from before the change.
 * @param key - The key of the member that takes the new size.
 * @param size - The new size of that member.
 * @returns the group with its new sizes. The group stops as one when its smallest
 * member reaches the least size of a row or column.
 */
export const scale = (start: Sized[], key: string, size: number): Sized[] => {
  const from = start.find((s) => s.key === key)?.size;
  if (from == null) return [];
  const smallest = Math.min(...start.map((s) => s.size));
  const factor = Math.max(size / from, Math.min(1, table.MIN_CELL_DIM / smallest));
  return start.map((s) => ({ key: s.key, size: Math.round(s.size * factor) }));
};
