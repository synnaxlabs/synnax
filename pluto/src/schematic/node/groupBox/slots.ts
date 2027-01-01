// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { box, type dimensions, direction, xy } from "@synnaxlabs/x";

import type { Keepout } from "@/schematic/keepout";

/** Part is the body of a part of a group, and how far it draws past the body. */
export interface Part {
  box: box.Box;
  reach?: Keepout.Reach;
}

/** Item is a part of a group, by its key. */
export interface Item extends Part {
  key: string;
  /** tee is true for a tee of the lines. A group fits it but does not line up by it. */
  tee?: boolean;
}

/** drawnBox returns the box that a part draws in, with its names and its readout. */
export const drawnBox = ({ box: body, reach }: Part): box.Box => {
  if (reach == null) return body;
  const { above, below, left, right } = reach;
  return box.construct(xy.translate(box.topLeft(body), { x: -left, y: -above }), {
    width: box.width(body) + left + right,
    height: box.height(body) + above + below,
  });
};

/** partIn returns the part that draws in the box and has the body. */
export const partIn = (drawn: box.Box, body: box.Box): Part => ({
  box: body,
  reach: {
    above: box.top(body) - box.top(drawn),
    below: box.bottom(drawn) - box.bottom(body),
    left: box.left(body) - box.left(drawn),
    right: box.right(drawn) - box.right(body),
  },
});

/** Gap is the space between two columns, or between two lines, of a layout. */
export interface Gap {
  /** axis is "x" for a space between two columns. */
  axis: direction.Direction;
  /** index counts the gaps along the axis, from the first. */
  index: number;
  /** box is where the gap is, from the top left of the layout. */
  box: box.Box;
  /** mid is the middle of the first body beside the gap, along the gap. */
  mid: number;
}

/** Slots are the places that a layout gives to parts. */
export interface Slots {
  /** at holds the top left of each body, in their order, from that of the layout. */
  at: xy.XY[];
  gaps: Gap[];
  size: dimensions.Dimensions;
}

const SHARE: Record<schematic.SideAlign, number> = { start: 0, center: 0.5, end: 1 };

const columnsOf = (layout: schematic.GroupLayout, count: number): number => {
  if (layout.type === "row") return Math.max(1, count);
  return layout.type === "column" ? 1 : layout.columns;
};

/** Span is a body along an axis, and how far its part draws before and after it. */
interface Span {
  size: number;
  before: number;
  after: number;
}

const spanOf = ({ box: body, reach }: Part, axis: direction.Direction): Span =>
  axis === "x"
    ? { size: box.width(body), before: reach?.left ?? 0, after: reach?.right ?? 0 }
    : { size: box.height(body), before: reach?.above ?? 0, after: reach?.below ?? 0 };

/** Track is the room of a column, or of a line, in which the bodies line up. */
interface Track {
  /** start and end are the edges of the room, from the start of the layout. */
  start: number;
  end: number;
  /** body is where the largest body starts, and size is how large it is. */
  body: number;
  size: number;
}

// tracksOf lines up the bodies of each track by the share, and leaves room for what the
// parts draw past the largest of them.
const tracksOf = (tracks: Span[][], share: number, gap: number): Track[] => {
  let next = 0;
  return tracks.map((spans) => {
    const start = next;
    const size = Math.max(...spans.map((s) => s.size));
    const before = spans.map((s) => s.before - (size - s.size) * share);
    const after = spans.map((s) => s.after - (size - s.size) * (1 - share));
    const body = start + Math.max(0, ...before);
    const end = body + size + Math.max(0, ...after);
    next = end + gap;
    return { start, end, body, size };
  });
};

/**
 * slotsOf places the parts in their order. Their bodies line up, so a line that joins
 * two of them stays straight, and no name or readout draws over the part beside it. The
 * parts align across the layout: a column aligns them from left to right, and a row and
 * a grid from top to bottom.
 */
export const slotsOf = (
  parts: readonly Part[],
  layout: schematic.GroupLayout,
): Slots => {
  const { gap, align } = layout;
  const columns = columnsOf(layout, parts.length);
  const trackOf = (i: number, axis: direction.Direction): number =>
    axis === "x" ? i % columns : Math.floor(i / columns);
  const shareOf = (axis: direction.Direction): number =>
    (axis === "x") === (layout.type === "column") ? SHARE[align] : 0;
  const along = (axis: direction.Direction): Track[] => {
    const spans: Span[][] = [];
    for (const [i, part] of parts.entries())
      (spans[trackOf(i, axis)] ??= []).push(spanOf(part, axis));
    return tracksOf(spans, shareOf(axis), gap);
  };
  const tracks = { x: along("x"), y: along("y") };
  const placeOf = (i: number, axis: direction.Direction): number => {
    const { body, size } = tracks[axis][trackOf(i, axis)];
    return Math.round(body + (size - spanOf(parts[i], axis).size) * shareOf(axis));
  };
  const size = { width: tracks.x.at(-1)?.end ?? 0, height: tracks.y.at(-1)?.end ?? 0 };
  const gapsOf = (axis: direction.Direction): Gap[] => {
    const side = tracks[direction.swap(axis)][0];
    return tracks[axis].slice(1).map(({ start }, index) => ({
      axis,
      index,
      box:
        axis === "x"
          ? box.construct({ x: start - gap, y: 0 }, { ...size, width: gap })
          : box.construct({ x: 0, y: start - gap }, { ...size, height: gap }),
      mid: side.body + side.size / 2,
    }));
  };
  return {
    size,
    at: parts.map((_, i) => ({ x: placeOf(i, "x"), y: placeOf(i, "y") })),
    gaps: [...gapsOf("x"), ...gapsOf("y")],
  };
};

// A grid reads line by line. In one that is laid out, an item starts a new line when
// the line has an item in its column, or ends above it: both hold however the items
// align and whatever grew since. Loose items start one below the middle of the first.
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
    const { at } = slotsOf(next, layout);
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
