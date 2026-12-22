// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { type direction, location, xy } from "@synnaxlabs/x";

import { Handle } from "@/schematic/node/common/handle";

/** Frame is how a body turns on the screen, which the sides of its places turn with. */
export interface Frame {
  orientation: location.Outer;
  mirrored: boolean;
}

/** UPRIGHT is the frame of a body that does not turn. */
export const UPRIGHT: Frame = { orientation: "left", mirrored: false };

const TURNING: ReadonlySet<string> = new Set<schematic.NodeConfigType>([
  "symbol",
  "cylinder",
  "polygon",
  "scale",
]);

/** The fields of a node config that its places and their frame come from. */
export interface Placed {
  variant: string;
  places: schematic.Places;
  orientation?: location.Outer;
  mirrored?: boolean;
}

/** @returns the frame of the body that the config draws. */
export const frameOf = ({
  variant,
  orientation = "left",
  mirrored = false,
}: Placed): Frame => (TURNING.has(variant) ? { orientation, mirrored } : UPRIGHT);

const OUTER: location.Outer[] = ["top", "right", "bottom", "left"];

/** @returns where a side of the body sits on the screen once the body turns. */
const turn = (
  side: location.Location,
  { orientation, mirrored }: Frame,
): location.Location => {
  if (side === "center") return side;
  const flipped =
    mirrored && location.direction(side) === "x" ? location.swap(side) : side;
  return Handle.smart(flipped, orientation);
};

/** @returns the side of the body that a side of the screen shows. */
const unturn = (side: location.Location, frame: Frame): location.Location =>
  OUTER.find((s) => turn(s, frame) === side) ?? "center";

const turnNudge = ({ x, y }: xy.XY, { orientation, mirrored }: Frame): xy.XY => {
  const fx = mirrored ? -x : x;
  if (orientation === "right") return { x: -fx, y: -y };
  if (orientation === "top") return { x: y, y: -fx };
  if (orientation === "bottom") return { x: -y, y: fx };
  return { x: fx, y };
};

const unturnNudge = ({ x, y }: xy.XY, { orientation, mirrored }: Frame): xy.XY => {
  let from: xy.XY = { x, y };
  if (orientation === "right") from = { x: -x, y: -y };
  if (orientation === "top") from = { x: -y, y: x };
  if (orientation === "bottom") from = { x: y, y: -x };
  return mirrored ? { x: -from.x, y: from.y } : from;
};

const SWAPPED: Record<schematic.SideAlign, schematic.SideAlign> = {
  start: "end",
  center: "center",
  end: "start",
};

const turnAlign = (
  align: schematic.SideAlign,
  side: location.Location,
  frame: Frame,
): schematic.SideAlign => {
  const end = turn(location.direction(side) === "y" ? "right" : "bottom", frame);
  return end === "right" || end === "bottom" ? align : SWAPPED[align];
};

/** Placeable is an item that sits around a body. */
export interface Placeable {
  itemKey: string;
  /** location is the side of the screen that the item starts on. */
  location: location.Location;
  /** fixed keeps the item in its location, after every other item there. */
  fixed?: boolean;
}

export interface Arranged<I extends Placeable> {
  item: I;
  /** nudge is how far the item sits from its place on the screen. */
  nudge: xy.XY;
}

/** Side is one side of the screen as it draws. */
export interface Side<I extends Placeable = Placeable> {
  side: location.Location;
  /** direction is y for a stack and x for a row. */
  direction: direction.Direction;
  align: schematic.SideAlign;
  /** items are in the order that they draw. */
  items: Arranged<I>[];
}

export type Sides<I extends Placeable = Placeable> = Record<location.Location, Side<I>>;

/** @returns whether an item can sit on a side of its body. Only a label sits inside. */
export const canHold = (
  itemKey: string,
  side: location.Location,
  allowCenter: boolean,
): boolean => side !== "center" || (allowCenter && itemKey === "label");

/** @returns whether a person laid out the side, so it no longer draws as a default. */
export const isLaidOut = ({ side, direction, align }: Side): boolean =>
  direction !== location.direction(side) || align !== "center";

/**
 * arrange returns the items on each side of the screen. An item that the places do not
 * list sits at its own location, before the first listed item that comes later in the
 * order of items.
 * @param items - The items of the body, in their default order.
 * @param allowCenter - Whether the body can hold its label.
 */
export const arrange = <I extends Placeable>(
  items: I[],
  places: schematic.Places,
  frame: Frame,
  allowCenter: boolean,
): Sides<I> => {
  const side = (stored: location.Location): Side<I> => {
    const loc = turn(stored, frame);
    const layout = places.sides.find((s) => s.side === stored);
    const align = layout?.align ?? "center";
    return {
      side: loc,
      direction: layout?.direction ?? location.direction(loc),
      align: loc === "center" ? "center" : turnAlign(align, stored, frame),
      items: [],
    };
  };
  const all = [...OUTER, "center" as const].map(side);
  const sides = Object.fromEntries(all.map((s) => [s.side, s])) as Sides<I>;
  const movable = items.filter((i) => !i.fixed);
  const listed = new Set<I>();
  for (const { item: key, side: stored, nudge } of places.items) {
    const item = movable.find((i) => i.itemKey === key);
    const loc = turn(stored, frame);
    if (item == null || !canHold(key, loc, allowCenter)) continue;
    listed.add(item);
    sides[loc].items.push({ item, nudge: turnNudge(nudge, frame) });
  }
  movable.forEach((item, i) => {
    if (listed.has(item)) return;
    const on = sides[item.location].items;
    const next = on.findIndex((o) => listed.has(o.item) && movable.indexOf(o.item) > i);
    on.splice(next === -1 ? on.length : next, 0, { item, nudge: xy.ZERO });
  });
  items.forEach((item) => {
    if (item.fixed) sides[item.location].items.push({ item, nudge: xy.ZERO });
  });
  return sides;
};

/** @returns a text that changes when the place of an item on the screen changes. */
export const layoutKey = (sides: Sides): string =>
  Object.values(sides)
    .filter(({ items }) => items.length > 0)
    .map(({ side, direction, align, items }) => {
      const keys = items.map(
        ({ item, nudge }) => `${item.itemKey} ${nudge.x} ${nudge.y}`,
      );
      return `${side} ${direction} ${align} ${keys.join()}`;
    })
    .join("|");

/**
 * sideOf returns the side of the screen that the config places an item on.
 * @param start - The side that the item sits on until a person moves it.
 */
export const sideOf = (
  config: Placed,
  item: schematic.ItemKind,
  start: location.Location,
  allowCenter: boolean = false,
): location.Location => {
  const placed = config.places.items.find((i) => i.item === item);
  if (placed == null) return start;
  const side = turn(placed.side, frameOf(config));
  return canHold(item, side, allowCenter) ? side : start;
};

/**
 * move returns the places with an item last on a side of the screen, or the same places
 * when it is already there. An item back on its start side leaves the places.
 * @param start - The side that the item sits on until a person moves it.
 */
export const move = (
  places: schematic.Places,
  frame: Frame,
  item: schematic.ItemKind,
  side: location.Location,
  start: location.Location,
): schematic.Places => {
  const stored = unturn(side, frame);
  if (places.items.some((i) => i.item === item && i.side === stored)) return places;
  const items = places.items.filter((i) => i.item !== item);
  if (side !== start) items.push({ item, side: stored, nudge: xy.ZERO });
  return { ...places, items };
};

/**
 * write returns the places with sides of the screen stored as they draw, each with
 * every item on it. An item that a side does not show keeps its place.
 */
export const write = (
  places: schematic.Places,
  frame: Frame,
  sides: Side[],
): schematic.Places => {
  let { items, sides: layouts } = places;
  const drawn = new Set<string>(
    sides.flatMap((s) => s.items.map(({ item }) => item.itemKey)),
  );
  sides.forEach((s) => {
    const side = unturn(s.side, frame);
    const next = s.items.flatMap(({ item, nudge }): schematic.PlacedItem[] => {
      const kind = schematic.itemKindZ.safeParse(item.itemKey);
      if (item.fixed === true || !kind.success) return [];
      return [{ item: kind.data, side, nudge: unturnNudge(nudge, frame) }];
    });
    // An item with no drawing goes after the item that it followed.
    const old = items.filter((i) => i.side === side);
    old.forEach((item, i) => {
      if (drawn.has(item.item)) return;
      const at = next.findIndex((n) => n.item === old[i - 1]?.item);
      next.splice(at + 1, 0, item);
    });
    items = [
      ...items.filter((i) => i.side !== side && !next.some((n) => n.item === i.item)),
      ...next,
    ];
    layouts = layouts.filter((l) => l.side !== side);
    if (next.length > 0 && isLaidOut(s)) {
      const { direction, align } = s;
      layouts = [...layouts, { side, direction, align: turnAlign(align, side, frame) }];
    }
  });
  return { items, sides: layouts };
};

/** @returns the side with an item moved off its place, in the pixels of the screen. */
export const nudge = <I extends Placeable>(
  side: Side<I>,
  itemKey: string,
  offset: xy.XY,
): Side<I> => ({
  ...side,
  items: side.items.map((i) =>
    i.item.itemKey === itemKey ? { ...i, nudge: xy.translate(i.nudge, offset) } : i,
  ),
});

/** @returns the places that draw the same on a body with another frame. */
export const reframe = (
  places: schematic.Places,
  from: Frame,
  to: Frame,
): schematic.Places => {
  if (from.orientation === to.orientation && from.mirrored === to.mirrored)
    return places;
  const { items, sides } = places;
  const move = (side: location.Location) => unturn(turn(side, from), to);
  return {
    items: items.map((i) => ({
      ...i,
      side: move(i.side),
      nudge: unturnNudge(turnNudge(i.nudge, from), to),
    })),
    sides: sides.map((s) => ({
      ...s,
      side: move(s.side),
      align: turnAlign(turnAlign(s.align, s.side, from), move(s.side), to),
    })),
  };
};
