// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type dimensions, direction, type xy } from "@synnaxlabs/x";

import { CSS } from "@/css";
import { offsetOf, type Sizes } from "@/table/sizing";

/** The first columns (x) and rows (y) of a table, which stay in view. */
export interface Frozen {
  count: xy.XY;
  /** Their size, in px. */
  size: xy.XY;
}

/** The axes on which a part of a table stays in view while the table scrolls. */
export type Stays = Record<direction.Direction, boolean>;

// The least space beside the frozen part, in px. The controls that add rows and columns
// take 69 px after the table, and a scrollbar 6 px. With less space, the end of the
// table would push the frozen part out of view.
const LEAST_BODY = 78;

export interface ConstructArgs {
  sizes: Sizes;
  /** How many columns and rows a person froze. */
  count: xy.XY;
  /** The size of the space that shows the table, or zero before it is measured. */
  view: dimensions.Dimensions;
  /** The size of the strips with the letters and the numbers, in px. */
  inset: number;
}

/**
 * @returns the rows and columns that stay in view. An axis has none when too little of
 * the table could scroll beside them, or when they are the whole table.
 */
export const construct = ({ sizes, count, view, inset }: ConstructArgs): Frozen => {
  const along = (dir: direction.Direction): [number, number] => {
    const size = offsetOf(sizes[dir], count[dir]);
    const space = view[direction.dimension(dir)];
    const fits = space === 0 || space - inset - size >= LEAST_BODY;
    return fits && count[dir] < sizes[dir].length ? [count[dir], size] : [0, 0];
  };
  const [x, width] = along("x");
  const [y, height] = along("y");
  return { count: { x, y }, size: { x: width, y: height } };
};

/** @returns whether a cell stays in view on each axis. */
export const staysOf = ({ count }: Frozen, at: xy.XY): Stays => ({
  x: at.x < count.x,
  y: at.y < count.y,
});

/** The level at which the cells of a part draw. */
export const LEVEL = CSS.variable("table-level");

/**
 * @returns the level of the cells of a part. Their lines, and the content of a merged
 * cell, are one level up. What hides the cells that scroll under them is one down.
 */
export const levelOf = ({ x, y }: Stays): number => 3 * Number(x) + 6 * Number(y);

/** @returns the parts of a table, from the back to the front. The first one scrolls. */
export const partsOf = ({ count: { x, y } }: Frozen): Stays[] => [
  { x: false, y: false },
  ...(x > 0 ? [{ x: true, y: false }] : []),
  ...(y > 0 ? [{ x: false, y: true }] : []),
  ...(x > 0 && y > 0 ? [{ x: true, y: true }] : []),
];

/**
 * @returns how many rows or columns stay in view after moves of single ones. One that
 * moves in among the frozen ones joins them, and one that moves out leaves them.
 */
export const countAfter = (
  count: number,
  moves: Array<{ from: number; to: number }>,
): number =>
  moves.reduce((n, { from, to }) => n - Number(from < n) + Number(to < n), count);

/** Where each row or column stays, in px from the edge of the view. */
export type Places = (number | undefined)[];

/** @returns the part of the zone of a table that one of its parts shows. */
export const zoneOf = ({ size }: Frozen, stays: Stays, zone: box.Box): box.Box =>
  box.construct(
    { x: stays.x ? 0 : box.left(zone), y: stays.y ? 0 : box.top(zone) },
    {
      width: stays.x ? size.x : box.width(zone),
      height: stays.y ? size.y : box.height(zone),
    },
  );

/**
 * @returns the places of the rows or columns that stay in view, and undefined for the
 * others.
 * @param kept - The indices of the ones that stay.
 */
export const placesOf = (
  sizes: number[],
  kept: number[],
  inset: number,
): Places | undefined =>
  kept.length === 0
    ? undefined
    : sizes.map((_, i) => (kept.includes(i) ? inset + offsetOf(sizes, i) : undefined));
