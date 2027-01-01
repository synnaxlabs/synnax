// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { bounds, box, type direction, type xy } from "@synnaxlabs/x";

import { Node } from "@/schematic/node";

const { SPACING_BOUNDS } = Node.GroupBox;

export type Side = keyof schematic.Padding;

export const SIDES: readonly Side[] = ["top", "right", "bottom", "left"];

const PAIRS: Record<Side, readonly Side[]> = {
  top: ["top", "bottom"],
  bottom: ["top", "bottom"],
  left: ["left", "right"],
  right: ["left", "right"],
};

/** STEP is how far apart the values are that a drag with Shift gives. */
const STEP = 10;

export interface Keys {
  altKey: boolean;
  shiftKey: boolean;
}

/** scopeOf returns the sides that a bar sets: its own, with Alt also the one across,
 * and with Alt and Shift all four. */
export const scopeOf = (side: Side, { altKey, shiftKey }: Keys): readonly Side[] => {
  if (!altKey) return [side];
  return shiftKey ? SIDES : PAIRS[side];
};

const clamp = (value: number, step = 1): number =>
  bounds.clamp(SPACING_BOUNDS, Math.round(value / step) * step);

/**
 * dragGap returns the gap that a drag of a bar by a distance gives. The part after the
 * bar follows the pointer, so a later bar shares the distance with each gap before it.
 */
export const dragGap = (
  start: number,
  index: number,
  by: number,
  { shiftKey }: Keys,
): number => clamp(start + by / (index + 1), shiftKey ? STEP : 1);

/** dragPadding returns the padding that a drag of the bar of a side gives. The edge of
 * the group follows the pointer, and the parts stay. */
export const dragPadding = (
  start: schematic.Padding,
  side: Side,
  by: number,
  keys: Keys,
): schematic.Padding => {
  const out = side === "left" || side === "top" ? -1 : 1;
  const step = keys.shiftKey && !keys.altKey ? STEP : 1;
  return withSides(start, scopeOf(side, keys), clamp(start[side] + out * by, step));
};

/** withSides returns the padding with the value on the sides. */
export const withSides = (
  padding: schematic.Padding,
  sides: readonly Side[],
  value: number,
): schematic.Padding => {
  const next = { ...padding };
  for (const side of sides) next[side] = value;
  return next;
};

/** Band is a stretch of spacing that a bar sets. */
export interface Band {
  /** axis is "x" for a bar that moves sideways. */
  axis: direction.Direction;
  /** box is where the band is, in the diagram. */
  box: box.Box;
  /** mid is where the bar sits along the band, from its start. */
  mid: number;
}

/** bandOf returns the band of the padding of a side. Its bar lines up with the bars of
 * the gaps. */
export const bandOf = (
  side: Side,
  { box: b, gaps }: Pick<Node.GroupBox.Frame, "box" | "gaps">,
  padding: schematic.Padding,
): Band => {
  const axis = side === "left" || side === "right" ? "x" : "y";
  const size = padding[side];
  const at = { ...box.topLeft(b) };
  if (side === "right") at.x = box.right(b) - size;
  if (side === "bottom") at.y = box.bottom(b) - size;
  const { width, height } = box.dims(b);
  const gap = gaps.find((g) => g.axis === axis);
  if (axis === "x") {
    const mid = gap == null ? height / 2 : box.top(gap.box) + gap.mid - at.y;
    return { axis, box: box.construct(at, { width: size, height }), mid };
  }
  const mid = gap == null ? width / 2 : box.left(gap.box) + gap.mid - at.x;
  return { axis, box: box.construct(at, { width, height: size }), mid };
};

/** Reach is how far a bar takes presses from its middle, along its band and across. */
export interface Reach {
  along: number;
  across: number;
}

/**
 * clearOf returns the band with its bar off each point that pipes connect to. The bar
 * moves along the band, to the nearest place that covers none.
 */
export const clearOf = (band: Band, points: readonly xy.XY[], reach: Reach): Band => {
  const { axis, box: b, mid } = band;
  const center = box.center(b);
  const [along, start] =
    axis === "x" ? (["y", box.top(b)] as const) : (["x", box.left(b)] as const);
  const taken = points
    .filter((p) => Math.abs(p[axis] - center[axis]) < reach.across)
    .map((p) => p[along] - start);
  const free = (at: number): boolean =>
    taken.every((t) => Math.abs(t - at) >= reach.along);
  if (free(mid)) return band;
  const places = taken
    .flatMap((t) => [t - reach.along, t + reach.along])
    .filter(free)
    .sort((x, y) => Math.abs(x - mid) - Math.abs(y - mid));
  return { ...band, mid: places[0] ?? mid };
};
