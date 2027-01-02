// Copyright 2027 Synnax Labs, Inc.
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

// A mirrored turn and a half turn undo themselves.
const invert = (frame: Frame): Frame =>
  frame.mirrored || location.direction(frame.orientation) === "x"
    ? frame
    : { ...frame, orientation: location.swap(frame.orientation) };

/** @returns the side of the body that a side of the screen shows. */
const unturn = (side: location.Location, frame: Frame): location.Location =>
  turn(side, invert(frame));

// A subtraction from zero keeps the turn of a zero from being -0.
const turnNudge = ({ x, y }: xy.XY, { orientation, mirrored }: Frame): xy.XY => {
  const fx = mirrored ? 0 - x : x;
  if (orientation === "right") return { x: 0 - fx, y: 0 - y };
  if (orientation === "top") return { x: y, y: 0 - fx };
  if (orientation === "bottom") return { x: 0 - y, y: fx };
  return { x: fx, y };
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
  /** floating keeps the item off the sides until a person places it, so it takes no
   * room there and moves no other item. */
  floating?: boolean;
  /** textDirection is the way that the text of the item runs. Defaults to x. */
  textDirection?: direction.Direction;
}

export interface Arranged<I extends Placeable> {
  item: I;
  /** nudge is how far the item sits from its place on the screen. */
  nudge: xy.XY;
}

/** Side is one side of the screen as it draws. */
export interface Side<I extends Placeable = Placeable> {
  side: location.Location;
  /** direction is y for a stack and x for items side by side. */
  direction: direction.Direction;
  align: schematic.SideAlign;
  /** items are in the order that they draw. */
  items: Arranged<I>[];
}

export type Sides<I extends Placeable = Placeable> = Record<location.Location, Side<I>>;

/** Inside lists the items that a body can hold inside its drawing. */
export type Inside = readonly schematic.ItemKind[];

/** @returns whether an item can sit on a side of its body. */
export const canHold = (
  itemKey: string,
  side: location.Location,
  inside: Inside,
): boolean => side !== "center" || inside.some((item) => item === itemKey);

/** @returns the direction of a side that nobody laid out. Items stack above, below, and
 * in the center, and sit side by side beside the body. */
export const startDirection = (side: location.Location): direction.Direction =>
  side === "center" ? "y" : location.direction(side);

/** @returns whether a person laid out the side, so it no longer draws as a default. */
export const isLaidOut = ({ side, direction, align }: Side): boolean =>
  direction !== startDirection(side) || align !== "center";

/**
 * arrange returns the items on each side of the screen. An item that the places do not
 * list sits at its own location, before the first listed item that comes later in the
 * order of items. A floating item that the places do not list is on no side.
 * @param items - The items of the body, in their default order.
 */
export const arrange = <I extends Placeable>(
  items: I[],
  places: schematic.Places,
  frame: Frame,
  inside: Inside,
): Sides<I> => {
  const side = (stored: location.Location): Side<I> => {
    const loc = turn(stored, frame);
    const layout = places.sides.find((s) => s.side === stored);
    const align = layout?.align ?? "center";
    return {
      side: loc,
      direction: layout?.direction ?? startDirection(loc),
      align: loc === "center" ? "center" : turnAlign(align, stored, frame),
      items: [],
    };
  };
  const all = [...OUTER, "center" as const].map(side);
  const sides = Object.fromEntries(all.map((s) => [s.side, s])) as Sides<I>;
  const listed = new Set<I>();
  for (const { item: key, side: stored, nudge } of places.items) {
    const item = items.find((i) => i.itemKey === key);
    const loc = turn(stored, frame);
    if (item == null || !canHold(key, loc, inside)) continue;
    listed.add(item);
    sides[loc].items.push({ item, nudge: turnNudge(nudge, frame) });
  }
  for (const [i, item] of items.entries()) {
    if (listed.has(item) || item.floating === true) continue;
    const on = sides[item.location].items;
    const next = on.findIndex((o) => listed.has(o.item) && items.indexOf(o.item) > i);
    on.splice(next === -1 ? on.length : next, 0, { item, nudge: xy.ZERO });
  }
  return sides;
};

/** @returns whether a side holds the item, which is false while the item floats. */
export const holds = (sides: Sides, itemKey: string): boolean =>
  Object.values(sides).some(({ items }) =>
    items.some(({ item }) => item.itemKey === itemKey),
  );

// Along the text first: at its start, then at its end.
const EDGES: Record<direction.Direction, location.Outer[]> = {
  x: ["left", "right", "top", "bottom"],
  y: ["top", "bottom", "right", "left"],
};

/**
 * freeEdge returns the edge of an item that faces neither the body nor another item. Of
 * several, it returns the start of the text of the item, then the end.
 */
export const freeEdge = (sides: Sides, itemKey: string): location.Outer => {
  for (const { side, direction: dir, items } of Object.values(sides)) {
    const index = items.findIndex(({ item }) => item.itemKey === itemKey);
    if (index === -1) continue;
    const taken = new Set<location.Location>([location.swap(side)]);
    if (index > 0) taken.add(dir === "x" ? "left" : "top");
    if (index < items.length - 1) taken.add(dir === "x" ? "right" : "bottom");
    const edges = EDGES[items[index].item.textDirection ?? "x"];
    return edges.find((edge) => !taken.has(edge)) ?? edges[0];
  }
  return "left";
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
  inside: Inside = [],
): location.Location => {
  const placed = config.places.items.find((i) => i.item === item);
  if (placed == null) return start;
  const side = turn(placed.side, frameOf(config));
  return canHold(item, side, inside) ? side : start;
};

/**
 * isLabelInside returns whether the label sits inside the body, which no turn of the
 * body changes.
 * @param start - The side that the label sits on until a person moves it.
 */
export const isLabelInside = (
  { items }: schematic.Places,
  start: location.Location,
  inside: Inside = [],
): boolean => {
  const side = items.find((i) => i.item === "label")?.side ?? start;
  return side === "center" && (start === "center" || canHold("label", side, inside));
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
  for (const s of sides) {
    const side = unturn(s.side, frame);
    const next = s.items.flatMap(({ item, nudge }): schematic.PlacedItem[] => {
      const kind = schematic.itemKindZ.safeParse(item.itemKey);
      if (!kind.success) return [];
      return [{ item: kind.data, side, nudge: turnNudge(nudge, invert(frame)) }];
    });
    // An item with no drawing goes after the closest item before it that stays.
    let after = -1;
    for (const item of items) {
      if (item.side !== side) continue;
      const at = next.findIndex((n) => n.item === item.item);
      if (at !== -1) after = at;
      else if (!drawn.has(item.item)) next.splice(++after, 0, item);
    }
    items = [
      ...items.filter((i) => i.side !== side && !next.some((n) => n.item === i.item)),
      ...next,
    ];
    layouts = layouts.filter((l) => l.side !== side);
    if (next.length > 0 && isLaidOut(s)) {
      const { direction, align } = s;
      layouts = [...layouts, { side, direction, align: turnAlign(align, side, frame) }];
    }
  }
  return { items, sides: layouts };
};

/**
 * drop returns the places with one item moved to where it sits on the given side, which
 * takes the direction and the alignment of that side. Every other item keeps its side.
 * The places stay the same when the sides do not show the item.
 * @param sides - The items as the places arrange them.
 * @param to - A side of the screen that holds the item, such as one that spots returns.
 */
export const drop = (
  places: schematic.Places,
  frame: Frame,
  sides: Sides,
  itemKey: string,
  to: Side,
): schematic.Places => {
  const isHeld = ({ item }: Arranged<Placeable>): boolean => item.itemKey === itemKey;
  const from = Object.values(sides).find(({ items }) => items.some(isHeld));
  const index = to.items.findIndex(isHeld);
  if (from == null || index === -1) return places;
  const before = new Set(to.items.slice(0, index).map(({ item }) => item.itemKey));
  const rest = sides[to.side].items.filter((i) => !isHeld(i));
  const at = rest.findLastIndex(({ item }) => before.has(item.itemKey)) + 1;
  const items = [...rest.slice(0, at), to.items[index], ...rest.slice(at)];
  const target = { ...to, items };
  if (from.side === to.side) return write(places, frame, [target]);
  const left = { ...from, items: from.items.filter((i) => !isHeld(i)) };
  return write(places, frame, [left, target]);
};

/**
 * dropAlike returns the places with an item moved as it moved on another symbol. A side
 * that holds other items keeps its alignment. It keeps its direction too, unless the
 * item landed beside another one there and has one item to sit beside here.
 * @param sides - The items as the places arrange them.
 * @param to - The side of the other symbol, with the items that it holds.
 */
export const dropAlike = (
  places: schematic.Places,
  frame: Frame,
  sides: Sides,
  itemKey: string,
  to: Side,
): schematic.Places => {
  const { direction, align, items } = sides[to.side];
  const others = items.filter(({ item }) => item.itemKey !== itemKey).length;
  if (others === 0) return drop(places, frame, sides, itemKey, to);
  const turns = others === 1 && to.items.length > 1;
  const own = { ...to, align, direction: turns ? to.direction : direction };
  return drop(places, frame, sides, itemKey, own);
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
  const sideIn = (side: location.Location) => unturn(turn(side, from), to);
  return {
    items: items.map((i) => ({
      ...i,
      side: sideIn(i.side),
      nudge: turnNudge(turnNudge(i.nudge, from), invert(to)),
    })),
    sides: sides.map((s) => ({
      ...s,
      side: sideIn(s.side),
      align: turnAlign(turnAlign(s.align, s.side, from), sideIn(s.side), to),
    })),
  };
};
