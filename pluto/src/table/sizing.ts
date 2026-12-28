// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { box, type dimensions, type direction, math, xy } from "@synnaxlabs/x";

/** A row or a column. */
export interface Sized {
  key: string;
  size: number;
}

/** The widths of the columns (x) and the heights of the rows (y) of a table, in px. */
export type Sizes = Record<direction.Direction, number[]>;

/** @returns the sizes of the columns and rows of a table. */
export const sizesOf = ({
  rows,
  columns,
}: Record<"rows" | "columns", { size: number }[]>): Sizes => ({
  x: columns.map(({ size }) => size),
  y: rows.map(({ size }) => size),
});

/** @returns the size of all the cells of a table, in px. */
export const totalOf = ({ x, y }: Sizes): dimensions.Dimensions => ({
  width: math.sum(x),
  height: math.sum(y),
});

/** @returns the keys of the rows or columns at the indices. */
export const keysAt = (items: Sized[], indices: number[]): string[] =>
  indices.map((i) => items[i].key);

/** @returns how far the row or column at an index is from the first one, in px. */
export const offsetOf = (sizes: number[], index: number): number =>
  math.sum(sizes.slice(0, index));

/** @returns the place of the cells from start to end, from the first cell, in px. */
export const rectOf = (
  sizes: Sizes,
  start: xy.XY,
  end: xy.XY = start,
): Record<"left" | "top" | "width" | "height", number> => {
  const left = offsetOf(sizes.x, start.x);
  const top = offsetOf(sizes.y, start.y);
  return {
    left,
    top,
    width: offsetOf(sizes.x, end.x + 1) - left,
    height: offsetOf(sizes.y, end.y + 1) - top,
  };
};

/**
 * @returns where a pointer is, from the first cell of a table, in px.
 * @param el - The table element. It is measured on each call, so a scroll during a drag
 * does not matter.
 * @param inset - The size of the strips with the letters and the numbers, in px.
 */
export const pointIn = (el: HTMLElement, inset: number, pointer: xy.Crude): xy.XY =>
  xy.sub(xy.sub(pointer, box.topLeft(box.construct(el))), inset);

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
 * Grows a group of rows or columns so that they keep their proportions.
 * @param start - The group, with its sizes from before the change.
 * @param by - How far the group as a whole grows, in px. Negative shrinks it.
 * @returns the group with its new sizes. The group stops as one when its smallest
 * member reaches the least size of a row or column.
 */
export const grow = (start: Sized[], by: number): Sized[] => {
  const sizes = start.map(({ size }) => size);
  const total = math.sum(sizes);
  const least = Math.min(1, table.MIN_CELL_DIM / Math.min(...sizes));
  const factor = Math.max((total + by) / total, least);
  return start.map(({ key, size }) => ({ key, size: Math.round(size * factor) }));
};
