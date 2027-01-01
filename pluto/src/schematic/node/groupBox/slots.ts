// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { box, type dimensions, type direction, xy } from "@synnaxlabs/x";

/** Item is a part of a group, and the box that it draws in. */
export interface Item {
  key: string;
  box: box.Box;
}

/** Gap is the space between two columns, or between two lines, of a layout. */
export interface Gap {
  /** axis is "x" for a space between two columns. */
  axis: direction.Direction;
  /** index counts the gaps along the axis, from the first. */
  index: number;
  /** box is where the gap is, from the top left of the layout. */
  box: box.Box;
  /** mid is the middle of the first part beside the gap, along the gap. */
  mid: number;
}

/** Slots are the places that a layout gives to parts. */
export interface Slots {
  /** at holds the top left of each part, in their order, from that of the layout. */
  at: xy.XY[];
  gaps: Gap[];
  size: dimensions.Dimensions;
}

const SHARE: Record<schematic.SideAlign, number> = { start: 0, center: 0.5, end: 1 };

const columnsOf = (layout: schematic.GroupLayout, count: number): number => {
  if (layout.type === "row") return Math.max(1, count);
  return layout.type === "column" ? 1 : layout.columns;
};

// startsOf returns where each track starts, and then where the one after the last would.
const startsOf = (sizes: number[], gap: number): number[] => {
  const starts = [0];
  for (const size of sizes) starts.push(starts[starts.length - 1] + size + gap);
  return starts;
};

/**
 * slotsOf places parts of the given sizes in their order. A column is as wide as its
 * widest part, and a line as high as its highest. The parts align across the layout: a
 * column aligns them from left to right, and a row and a grid from top to bottom.
 */
export const slotsOf = (
  sizes: readonly dimensions.Dimensions[],
  layout: schematic.GroupLayout,
): Slots => {
  const { gap, align } = layout;
  const columns = columnsOf(layout, sizes.length);
  const widths: number[] = [];
  const heights: number[] = [];
  for (const [i, { width, height }] of sizes.entries()) {
    const [column, line] = [i % columns, Math.floor(i / columns)];
    widths[column] = Math.max(widths[column] ?? 0, width);
    heights[line] = Math.max(heights[line] ?? 0, height);
  }
  const lefts = startsOf(widths, gap);
  const tops = startsOf(heights, gap);
  const size = {
    width: Math.max(0, lefts[widths.length] - gap),
    height: Math.max(0, tops[heights.length] - gap),
  };
  const across = layout.type === "column";
  return {
    size,
    at: sizes.map(({ width, height }, i) => {
      const [column, line] = [i % columns, Math.floor(i / columns)];
      const share = SHARE[align];
      return {
        x: Math.round(lefts[column] + (across ? (widths[column] - width) * share : 0)),
        y: Math.round(tops[line] + (across ? 0 : (heights[line] - height) * share)),
      };
    }),
    gaps: [
      ...widths.slice(1).map((_, index): Gap => ({
        axis: "x",
        index,
        box: box.construct(
          { x: lefts[index + 1] - gap, y: 0 },
          { width: gap, height: size.height },
        ),
        mid: heights[0] / 2,
      })),
      ...heights.slice(1).map((_, index): Gap => ({
        axis: "y",
        index,
        box: box.construct(
          { x: 0, y: tops[index + 1] - gap },
          { width: size.width, height: gap },
        ),
        mid: widths[0] / 2,
      })),
    ],
  };
};

// A grid reads line by line. In one that is laid out, an item starts a new line when the
// line has an item in its column, or ends above it: both hold however the items align
// and whatever grew since. Loose items start one below the middle of the first.
const linesOf = (items: readonly Item[], loose: boolean): Item[][] => {
  const lines: Item[][] = [];
  let bottom = 0;
  for (const item of items.toSorted((a, b) => box.top(a.box) - box.top(b.box))) {
    const { box: b } = item;
    const line = lines.at(-1);
    const joins =
      line != null &&
      (loose
        ? box.top(b) < box.center(line[0].box).y
        : box.top(b) < bottom &&
          !line.some((i) => Math.abs(box.left(i.box) - box.left(b)) < 1));
    if (joins) line.push(item);
    else lines.push([item]);
    bottom = joins ? Math.max(bottom, box.bottom(b)) : box.bottom(b);
  }
  return lines;
};

/**
 * inOrder returns the items in the order that the layout which placed them has, or line
 * by line, as a person reads, when none placed them.
 */
export const inOrder = (
  items: readonly Item[],
  type: schematic.GroupLayoutType | null,
): Item[] => {
  const byLeft = (a: Item, b: Item): number => box.left(a.box) - box.left(b.box);
  if (type === "row") return items.toSorted(byLeft);
  if (type === "column")
    return items.toSorted((a, b) => box.top(a.box) - box.top(b.box));
  return linesOf(items, type == null).flatMap((line) => line.toSorted(byLeft));
};

// insert adds the item at the place whose slot is nearest to where the item is.
const insert = (
  items: readonly Item[],
  item: Item,
  origin: xy.XY,
  layout: schematic.GroupLayout,
): Item[] => {
  const size = box.dims(item.box);
  let best: Item[] = [];
  let least = Infinity;
  for (let i = 0; i <= items.length; i++) {
    const next = items.toSpliced(i, 0, item);
    const { at } = slotsOf(
      next.map((n) => box.dims(n.box)),
      layout,
    );
    const slot = box.construct(xy.translate(origin, at[i]), size);
    const distance = xy.distance(box.center(slot), box.center(item.box));
    if (distance < least) [best, least] = [next, distance];
  }
  return best;
};

/**
 * withMoving returns the items in the order of the layout. The ones that move take the
 * places nearest to where they are, unless all of them move.
 * @param origin - The top left of the layout.
 */
export const withMoving = (
  items: readonly Item[],
  moving: (key: string) => boolean,
  origin: xy.XY,
  layout: schematic.GroupLayout,
): Item[] => {
  const still = items.filter((i) => !moving(i.key));
  if (still.length === 0) return inOrder(items, layout.type);
  let order = inOrder(still, layout.type);
  for (const item of inOrder(
    items.filter((i) => moving(i.key)),
    layout.type,
  ))
    order = insert(order, item, origin, layout);
  return order;
};
