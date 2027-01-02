// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { location, xy } from "@synnaxlabs/x";

import { rect } from "@/schematic/rect";

/** SIZE is the side of an icon at a scale of one. */
const SIZE = 20;

const GAP = 4;

/** ICON_ROOM is the size of a control icon and its gap from the symbol. */
export const ICON_ROOM = SIZE + GAP;

// A touch is not a cover.
const SLACK = 1.5;

/** @returns how large an icon draws, so it stays easy to click on a small schematic. */
export const scaleOf = (zoom: number): number => {
  if (zoom >= 0.7) return 1;
  return zoom >= 0.5 ? 1.3 : 1.8;
};

/** Part is a symbol whose icon needs a place, in the pixels of the canvas. */
export interface Part {
  key: string;
  /** origin is the top left of the node of the part. */
  origin: xy.XY;
  body: rect.Rect;
  /** readout is where the readout of the part draws. The icon sits beside it. */
  readout?: rect.Rect;
}

/** Drawn is what an icon keeps clear of. */
export interface Drawn {
  /** texts are names and readouts, which are the worst to cover. */
  texts: rect.Rect[];
  /** shapes are bodies and lines. */
  shapes: rect.Rect[];
}

type Place = [side: location.Outer, align: schematic.SideAlign];

const REST: Place[] = [
  ["bottom", "center"],
  ["top", "center"],
  ["right", "center"],
  ["left", "center"],
  ["bottom", "end"],
  ["bottom", "start"],
  ["top", "end"],
  ["top", "start"],
  ["right", "start"],
  ["right", "end"],
  ["left", "start"],
  ["left", "end"],
];

const BESIDE: Record<"left" | "right", Place[]> = {
  right: [["right", "center"], ["left", "center"], ...REST],
  left: [["left", "center"], ["right", "center"], ...REST],
};

const along = (
  align: schematic.SideAlign,
  start: number,
  end: number,
  size: number,
): number => {
  if (align === "start") return start;
  if (align === "end") return end - size;
  return (start + end - size) / 2;
};

const boxAt = ([side, align]: Place, by: rect.Rect, size: number): rect.Rect => {
  let left = along(align, by.left, by.right, size);
  let top = along(align, by.top, by.bottom, size);
  if (side === "left") left = by.left - GAP - size;
  if (side === "right") left = by.right + GAP;
  if (side === "top") top = by.top - GAP - size;
  if (side === "bottom") top = by.bottom + GAP;
  return { left, top, right: left + size, bottom: top + size };
};

/**
 * scaleIcon returns the box that an icon on a side of its body draws. It keeps the edge
 * that faces the body in place.
 * @param icon - The box of the icon at a scale of one.
 */
export const scaleIcon = (
  icon: rect.Rect,
  side: location.Outer,
  scale: number,
): rect.Rect => {
  const size = SIZE * scale;
  const grown = size - SIZE;
  const x = { left: 1, right: 0, top: 0.5, bottom: 0.5 }[side];
  const y = { left: 0.5, right: 0.5, top: 1, bottom: 0 }[side];
  const [left, top] = [icon.left - grown * x, icon.top - grown * y];
  return { left, top, right: left + size, bottom: top + size };
};

const boxOf = (spot: xy.XY, origin: xy.XY, size: number): rect.Rect => {
  const [left, top] = [origin.x + spot.x, origin.y + spot.y];
  return { left, top, right: left + size, bottom: top + size };
};

const contains = (outer: rect.Rect, inner: rect.Rect): boolean =>
  outer.left <= inner.left &&
  outer.right >= inner.right &&
  outer.top <= inner.top &&
  outer.bottom >= inner.bottom;

const shrink = ({ left, top, right, bottom }: rect.Rect): rect.Rect => ({
  left: left + SLACK,
  top: top + SLACK,
  right: right - SLACK,
  bottom: bottom - SLACK,
});

const TEXT_COST = 10;

/**
 * place returns the top left of the icon of each part, from the top left of its node.
 * An icon sits beside the readout of its part, or under the body, and takes the first
 * place that covers nothing. When every place covers something, it takes the one that
 * covers the least, and text counts the most. The result does not depend on who has
 * control, so an icon holds still when control changes.
 * @param kept - The spots of the parts whose icons stay. The other icons keep clear of
 * them.
 */
export const place = (
  parts: Part[],
  { texts, shapes }: Drawn,
  scale: number,
  kept: ReadonlyMap<string, xy.XY> = new Map(),
): Map<string, xy.XY> => {
  const size = SIZE * scale;
  const textCells = new rect.Cells(texts);
  const shapeCells = new rect.Cells(shapes);
  const spots = new Map<string, xy.XY>();
  for (const { key, origin } of parts) {
    const spot = kept.get(key);
    if (spot == null) continue;
    spots.set(key, spot);
    textCells.add(boxOf(spot, origin, size));
  }
  for (const { key, origin, body, readout } of parts) {
    if (spots.has(key)) continue;
    const by = readout ?? body;
    const places =
      readout == null
        ? REST
        : BESIDE[readout.right <= body.left + SLACK ? "left" : "right"];
    // A panel or a boundary around the part is its ground, and not in the way.
    const isGround = (r: rect.Rect): boolean => contains(r, by);
    let best = boxAt(places[0], by, size);
    let least = Infinity;
    for (const at of places) {
      const icon = boxAt(at, by, size);
      const area = shrink(icon);
      const cost =
        TEXT_COST * textCells.covered(area) +
        shapeCells.covered(area, Infinity, isGround);
      if (cost < least) [best, least] = [icon, cost];
      if (cost === 0) break;
    }
    // The next icons keep clear of this one.
    textCells.add(best);
    spots.set(key, { x: best.left - origin.x, y: best.top - origin.y });
  }
  return spots;
};
