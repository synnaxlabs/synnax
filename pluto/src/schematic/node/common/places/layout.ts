// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import {
  array,
  box,
  type dimensions,
  direction,
  type location,
  xy,
} from "@synnaxlabs/x";

import {
  canHold,
  type Inside,
  type Placeable,
  type Side,
  type Sides,
  startDirection,
} from "@/schematic/node/common/places/places";

/** Scale is the room of a scale that stands beside a body, in pixels. */
export interface Scale {
  /** side is the side of the screen that the scale stands on. */
  side: location.X;
  /** gap is the distance from the body to the scale. */
  gap: number;
  /** width is how far the scale reaches, numbers included. */
  width: number;
}

/** SCALE_END is the gap from the end of a scale to an item over or under it, in
 * pixels. Half the height of its last number is in it. */
export const SCALE_END = 9;

/** Body is the box that items sit around. */
export interface Body {
  box: box.Box;
  /** foot is the height of a part under the body that side items do not center on. */
  foot?: number;
  /** scale is the scale of the body. Items on its side go past it, and a stack at the
   * start or the end of that side goes over or under it. */
  scale?: Scale;
}

/** Spacing is the room between items, in pixels. */
export interface Spacing {
  /** offset is the room between the body and the items on a side. */
  offset: number;
  /** gap is the room between two items on a side. */
  gap: number;
}

export type Sizes = ReadonlyMap<string, dimensions.Dimensions>;

const along = (
  align: schematic.SideAlign,
  start: number,
  length: number,
  own: number,
): number => {
  if (align === "start") return start;
  if (align === "end") return start + length - own;
  return start + (length - own) / 2;
};

// A stack beside the body lines up on its edge that faces the body.
const FACING: Partial<Record<location.Location, schematic.SideAlign>> = {
  left: "end",
  right: "start",
};

/**
 * locate returns the box of each item on a side of the body, by the key of the item.
 * An item with no size takes no place.
 */
export const locate = (
  { side, direction: dir, align, items }: Side,
  { box: body, foot = 0, scale }: Body,
  sizes: Sizes,
  { offset, gap }: Spacing,
): Map<string, box.Box> => {
  const located = new Map<string, box.Box>();
  const shown = items.flatMap(({ item: { itemKey } }) => {
    const size = sizes.get(itemKey);
    return size == null ? [] : [{ itemKey, size }];
  });
  if (shown.length === 0) return located;
  const across = direction.swap(dir);
  const main = direction.dimension(dir);
  const cross = direction.dimension(across);
  const long = shown.reduce((sum, { size }) => sum + size[main], 0);
  const wide = Math.max(...shown.map(({ size }) => size[cross]));
  const total = xy.set(xy.construct(wide, wide), dir, long + gap * (shown.length - 1));
  const start = {
    x: along(align, box.left(body), box.width(body), total.x),
    y: along(align, box.top(body), box.height(body) - foot, total.y),
  };
  let out = offset;
  if (scale?.side === side) {
    const stacked = dir === "y" && align !== "center";
    out = stacked ? scale.gap : offset + scale.gap + scale.width;
    if (stacked && align === "start") start.y = box.top(body) - SCALE_END - total.y;
    if (stacked && align === "end") start.y = box.bottom(body) - foot + SCALE_END;
  }
  if (side === "left") start.x = box.left(body) - out - total.x;
  if (side === "right") start.x = box.right(body) + out;
  if (side === "top") start.y = box.top(body) - offset - total.y;
  if (side === "bottom") start.y = box.bottom(body) + offset;
  const lineUp = dir === "x" ? "center" : (FACING[side] ?? align);
  let at = start[dir];
  for (const { itemKey, size } of shown) {
    const off = along(lineUp, start[across], total[across], size[cross]);
    located.set(itemKey, box.construct(xy.set(xy.construct(off, off), dir, at), size));
    at += size[main] + gap;
  }
  return located;
};

/** @returns the box that each item on any side draws in, by the key of the item. */
export const locateAll = (
  sides: Sides,
  body: Body,
  sizes: Sizes,
  spacing: Spacing,
): Map<string, box.Box> => {
  const drawn = new Map<string, box.Box>();
  for (const side of Object.values(sides)) {
    const located = locate(side, body, sizes, spacing);
    for (const { item, nudge } of side.items) {
      const at = located.get(item.itemKey);
      if (at != null) drawn.set(item.itemKey, box.translate(at, nudge));
    }
  }
  return drawn;
};

/** Spot is a place that an item can take. */
export interface Spot<I extends Placeable = Placeable> {
  /** side is the side of the screen with the item in its place. */
  side: Side<I>;
  /** box is where the item draws in the place. */
  box: box.Box;
  /** next is the item beside the place, and undefined on a side with no other item. */
  next?: {
    itemKey: string;
    box: box.Box;
    direction: direction.Direction;
    before: boolean;
    /** between is true when an item sits on each side of the place. */
    between: boolean;
  };
}

const LOCATIONS: location.Location[] = ["top", "right", "bottom", "left", "center"];
const ALIGNS: schematic.SideAlign[] = ["start", "center", "end"];
const DIRECTIONS: direction.Direction[] = ["y", "x"];

/**
 * spots returns every place that an item can take around the body. A side with no other
 * item offers its start, its center, and its end, and the side of a scale also offers
 * the places over and under it. A side with one other item offers a stack and side by
 * side, and a side with more keeps its direction.
 */
export const spots = <I extends Placeable>(
  sides: Sides<I>,
  itemKey: string,
  body: Body,
  sizes: Sizes,
  spacing: Spacing,
  inside: Inside,
): Spot<I>[] => {
  const held = Object.values(sides)
    .flatMap(({ items }) => items)
    .find(({ item }) => item.itemKey === itemKey);
  if (held == null) return [];
  const entry = { item: held.item, nudge: xy.ZERO };
  const found: Spot<I>[] = [];
  for (const loc of LOCATIONS) {
    if (!canHold(itemKey, loc, inside)) continue;
    const side = sides[loc];
    const rest = side.items.filter(({ item }) => item !== held.item);
    const shown = rest.filter(({ item }) => sizes.has(item.itemKey));
    const add = (
      to: Side<I>,
      next?: Omit<NonNullable<Spot["next"]>, "box" | "itemKey">,
    ): void => {
      const boxes = locate(to, body, sizes, spacing);
      const own = boxes.get(itemKey);
      if (own == null) return;
      const at = to.items.findIndex(({ item }) => item === held.item);
      const visible = to.items.filter(({ item }) => boxes.has(item.itemKey));
      const index = visible.indexOf(to.items[at]);
      const beside = visible[next?.before === true ? index + 1 : index - 1];
      const by = beside == null ? undefined : boxes.get(beside.item.itemKey);
      found.push({
        side: to,
        box: own,
        next:
          next == null || by == null
            ? undefined
            : { ...next, itemKey: beside.item.itemKey, box: by },
      });
    };
    if (shown.length === 0) {
      const items = [entry, ...rest];
      const aligns = loc === "center" ? (["center"] as const) : ALIGNS;
      for (const align of aligns)
        add({ side: loc, direction: startDirection(loc), align, items });
      if (body.scale?.side === loc)
        for (const align of ["start", "end"] as const)
          add({ side: loc, direction: "y", align, items });
      continue;
    }
    const directions = shown.length === 1 ? DIRECTIONS : [side.direction];
    for (const dir of directions)
      for (let i = 0; i <= shown.length; i++) {
        const at = i === shown.length ? rest.length : rest.indexOf(shown[i]);
        const items = [...rest.slice(0, at), entry, ...rest.slice(at)];
        const before = i === 0;
        const between = !before && i < shown.length;
        add({ ...side, direction: dir, items }, { direction: dir, before, between });
      }
  }
  return found;
};

/** @returns the spot whose middle is closest to the middle of the held box. */
export const nearest = <I extends Placeable>(
  all: Spot<I>[],
  held: box.Box,
): Spot<I> | undefined => {
  const middle = box.center(held);
  return array.minBy(all, (spot) => xy.distance(box.center(spot.box), middle));
};

// How far past its neighbor an item goes before a stack turns into items side by side,
// or back, in pixels of the screen.
const TURN_MARGIN = 6;
// How much closer another spot must be before an item leaves the one it has, in pixels
// of the screen.
const STAY_MARGIN = 4;

export interface ChooseParams<I extends Placeable> {
  all: Spot<I>[];
  /** held is where the pointer holds the item. */
  held: box.Box;
  /** current is the spot that the item has now. */
  current?: Spot<I>;
  zoom: number;
}

/**
 * choose returns the spot whose middle is closest to the middle of a held item. An item
 * keeps its current spot until another is clearly closer, and a side keeps its
 * direction until the item is clearly past its neighbor there.
 */
export const choose = <I extends Placeable>({
  all,
  held,
  current,
  zoom,
}: ChooseParams<I>): Spot<I> | undefined => {
  const middle = box.center(held);
  const turnsEarly = ({ side }: Spot<I>): boolean => {
    if (current?.next == null || side.side !== current.side.side) return false;
    if (side.direction === current.side.direction) return false;
    const { box: neighbor, direction: dir } = current.next;
    const across = direction.swap(dir);
    const reach = box.dim(neighbor, across) / 2 + TURN_MARGIN / zoom;
    return Math.abs(middle[across] - box.center(neighbor)[across]) < reach;
  };
  return array.minBy(
    all.filter((spot) => !turnsEarly(spot)),
    (spot) => {
      const away = xy.distance(box.center(spot.box), middle);
      return spot === current ? away - STAY_MARGIN / zoom : away;
    },
  );
};
