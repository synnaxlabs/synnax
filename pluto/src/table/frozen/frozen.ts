// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type dimensions, direction, record, xy } from "@synnaxlabs/x";

import { offsetOf, type Sized, type Sizes } from "@/table/sizing";

/** The first columns (x) and rows (y) of a table, which stay in view. */
export interface Frozen {
  count: xy.XY;
  /** Their size, in px. */
  size: xy.XY;
}

/** Whether a part of a table stays in view on each axis while the table scrolls. */
export type Stays = Record<direction.Direction, boolean>;

// The least space beside the frozen part, in px. The controls that add rows and columns
// take 69 px after the table. With less space, the end of the table would push the
// frozen part out of view.
const LEAST_BODY = 72;

export interface ConstructArgs {
  rows: Sized[];
  columns: Sized[];
  sizes: Sizes;
  /** The key of the last frozen row. */
  row?: string;
  /** The key of the last frozen column. */
  column?: string;
  /** The size of the space that shows the table, or zero before it is measured. */
  view: dimensions.Dimensions;
  /** The size of the strips with the letters and the numbers, in px. */
  inset: number;
}

/**
 * @returns the rows and columns that stay in view. An axis has none when too little of
 * the table could scroll beside them, or when they are the whole table.
 */
export const construct = ({
  rows,
  columns,
  sizes,
  row,
  column,
  view,
  inset,
}: ConstructArgs): Frozen => {
  const items = { x: columns, y: rows };
  const last = { x: column, y: row };
  const count = { ...xy.ZERO };
  const size = { ...xy.ZERO };
  for (const dir of direction.DIRECTIONS) {
    const key = last[dir];
    const found = key == null ? 0 : record.indexOfKey(items[dir], key) + 1;
    if (found === items[dir].length) continue;
    const taken = offsetOf(sizes[dir], found);
    const space = view[direction.dimension(dir)];
    if (space > 0 && space - inset - taken < LEAST_BODY) continue;
    count[dir] = found;
    size[dir] = taken;
  }
  return { count, size };
};

/** @returns the parts of a table, from the back to the front. The first one scrolls. */
export const partsOf = ({ x, y }: xy.XY): Stays[] => [
  { x: false, y: false },
  ...(y > 0 ? [{ x: false, y: true }] : []),
  ...(x > 0 ? [{ x: true, y: false }] : []),
  ...(x > 0 && y > 0 ? [{ x: true, y: true }] : []),
];

/**
 * @returns how many rows or columns stay in view once one of them has moved. One that
 * moves in among the frozen ones joins them, and one that moves out leaves them.
 */
export const countAfterMove = (
  count: number,
  { from, to }: { from: number; to: number },
): number => count - Number(from < count) + Number(to < count);

/**
 * @returns where each row or column stays from the edge of the table, in px, or
 * undefined for one that scrolls.
 */
export const offsetsOf = (
  sizes: number[],
  count: number,
  inset: number,
): (number | undefined)[] =>
  sizes.map((_, i) => (i < count ? inset + offsetOf(sizes, i) : undefined));
