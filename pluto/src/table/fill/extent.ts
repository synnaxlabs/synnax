// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { math, type xy } from "@synnaxlabs/x";

import type { Extent } from "@/table/fill/plan";
import type { Block } from "@/table/layout";
import { offsetOf, type Sizes } from "@/table/sizing";

// How far the pointer goes into a row or column before the fill takes it, in px. The
// press lands a little past the corner of the block, which must not count.
const SLACK = 8;

// reach returns how many of the sizes a distance covers. The sizes repeat.
const reach = (sizes: number[], distance: number): number => {
  if (math.sum(sizes) <= 0) return 0;
  let count = 0;
  let edge = SLACK;
  while (distance > edge) {
    edge += sizes[count % sizes.length];
    count++;
  }
  return count;
};

/**
 * @returns how far a fill of the block goes with the pointer at a position. It goes one
 * way: the one in which the pointer is further from the block. Past the end of the
 * table, each new row or column has the size of the one that it repeats.
 */
export const extentAt = (
  sizes: Sizes,
  { start, end }: Block,
  pointer: xy.XY,
): Extent => {
  const past = (["x", "y"] as const).map((direction) => {
    const all = sizes[direction];
    const from = offsetOf(all, start[direction]);
    const own = all.slice(start[direction], end[direction] + 1);
    const to = from + math.sum(own);
    const at = pointer[direction];
    return { direction, own, before: from - at, after: at - to };
  });
  const [x, y] = past;
  const distanceOf = ({ before, after }: (typeof past)[number]) =>
    Math.max(before, after);
  const { direction, own, before, after } = distanceOf(x) > distanceOf(y) ? x : y;
  const all = sizes[direction];
  if (before > after) {
    const count = reach(all.slice(0, start[direction]).reverse(), before);
    return { direction, count: -Math.min(count, start[direction]) };
  }
  const rest = all.slice(end[direction] + 1);
  const covered = math.sum(rest);
  if (after <= covered + SLACK) return { direction, count: reach(rest, after) };
  // The fill repeats the block from its start, through the rest and on into new ones.
  const shift = rest.length % own.length;
  const cycle = [...own.slice(shift), ...own.slice(0, shift)];
  return { direction, count: rest.length + reach(cycle, after - covered) };
};
