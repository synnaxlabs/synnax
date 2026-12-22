// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { box, type dimensions, direction, location, type xy } from "@synnaxlabs/x";

import {
  canHold,
  type Placeable,
  type Side,
  type Sides,
} from "@/schematic/node/common/places/places";

/** Body is the box that items sit around. */
export interface Body {
  box: box.Box;
  /** foot is the height of a part under the body that side items do not center on. */
  foot?: number;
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

const SIZE = { x: "width", y: "height" } as const;

/**
 * locate returns the box of each item on a side of the body, by the key of the item.
 * An item with no size takes no place.
 */
export const locate = (
  { side, direction: dir, align, items }: Side,
  { box: body, foot = 0 }: Body,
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
  const long = shown.reduce((sum, { size }) => sum + size[SIZE[dir]], 0);
  const total = {
    [dir]: long + gap * (shown.length - 1),
    [across]: Math.max(...shown.map(({ size }) => size[SIZE[across]])),
  } as Record<direction.Direction, number>;
  const start = {
    x: along(align, box.left(body), box.width(body), total.x),
    y: along(align, box.top(body), box.height(body) - foot, total.y),
  };
  if (side === "left") start.x = box.left(body) - offset - total.x;
  if (side === "right") start.x = box.right(body) + offset;
  if (side === "top") start.y = box.top(body) - offset - total.y;
  if (side === "bottom") start.y = box.bottom(body) + offset;
  // A stack beside the body lines up on its edge that faces the body.
  const FACING: Partial<Record<location.Location, schematic.SideAlign>> = {
    left: "end",
    right: "start",
  };
  const cross = dir === "x" ? "center" : (FACING[side] ?? align);
  let at = start[dir];
  shown.forEach(({ itemKey, size }) => {
    const off = along(cross, start[across], total[across], size[SIZE[across]]);
    const position = { [dir]: at, [across]: off } as unknown as xy.XY;
    located.set(itemKey, box.construct(position, size));
    at += size[SIZE[dir]] + gap;
  });
  return located;
};

/** Spot is a place that an item can take. */
export interface Spot<I extends Placeable = Placeable> {
  /** side is the side of the screen with the item in its place. */
  side: Side<I>;
  /** box is where the item draws in the place. */
  box: box.Box;
  /** next is the item beside the place, and undefined on a side with no other item. */
  next?: { box: box.Box; direction: direction.Direction; before: boolean };
}

const LOCATIONS: location.Location[] = ["top", "right", "bottom", "left", "center"];
const ALIGNS: schematic.SideAlign[] = ["start", "center", "end"];
const DIRECTIONS: direction.Direction[] = ["y", "x"];

/**
 * spots returns every place that an item can take around the body. A side with no other
 * item offers its start, its center, and its end. A side with one other item offers a
 * stack and side by side, and a side with more keeps its direction.
 */
export const spots = <I extends Placeable>(
  sides: Sides<I>,
  itemKey: string,
  body: Body,
  sizes: Sizes,
  spacing: Spacing,
  allowCenter: boolean,
): Spot<I>[] => {
  const held = Object.values(sides)
    .flatMap(({ items }) => items)
    .find(({ item }) => item.itemKey === itemKey);
  if (held == null) return [];
  const entry = { item: held.item, nudge: { x: 0, y: 0 } };
  const found: Spot<I>[] = [];
  LOCATIONS.forEach((loc) => {
    if (!canHold(itemKey, loc, allowCenter)) return;
    const side = sides[loc];
    const rest = side.items.filter(({ item }) => item !== held.item);
    const shown = rest.filter(({ item }) => sizes.has(item.itemKey));
    const add = (to: Side<I>, next?: Omit<NonNullable<Spot["next"]>, "box">): void => {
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
        next: next == null || by == null ? undefined : { ...next, box: by },
      });
    };
    if (shown.length === 0) {
      const aligns = loc === "center" ? (["center"] as const) : ALIGNS;
      aligns.forEach((align) =>
        add({
          side: loc,
          direction: location.direction(loc),
          align,
          items: [entry, ...rest],
        }),
      );
      return;
    }
    const directions = shown.length === 1 ? DIRECTIONS : [side.direction];
    // An item that cannot move stays last.
    const movable = shown.filter(({ item }) => item.fixed !== true);
    directions.forEach((dir) => {
      for (let i = 0; i <= movable.length; i++) {
        const last = i === movable.length;
        const at = last
          ? rest.findLastIndex(({ item }) => item.fixed !== true) + 1
          : rest.indexOf(movable[i]);
        const items = [...rest.slice(0, at), entry, ...rest.slice(at)];
        const before = i === 0;
        add({ ...side, direction: dir, items }, { direction: dir, before });
      }
    });
  });
  return found;
};

const distance = (a: xy.XY, b: xy.XY): number => Math.hypot(a.x - b.x, a.y - b.y);

/** @returns the spot whose middle is closest to the middle of the held box. */
export const nearest = <I extends Placeable>(
  all: Spot<I>[],
  held: box.Box,
): Spot<I> | undefined => {
  const middle = box.center(held);
  let best: Spot<I> | undefined;
  let least = Infinity;
  all.forEach((spot) => {
    const far = distance(box.center(spot.box), middle);
    if (far >= least) return;
    least = far;
    best = spot;
  });
  return best;
};
