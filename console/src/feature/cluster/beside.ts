// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { dimensions, xy } from "@synnaxlabs/x";

import { CORE_RADIUS } from "@/feature/cluster/layout";

/** Two Cores with a link between them. */
export type Segment = [xy.XY, xy.XY];

/** Where a text can sit: how far along its link, and on which side of it. */
export interface Spot {
  along: number;
  side: 1 | -1;
}

/** The first one that is free wins. */
const SPOTS: Spot[] = [
  { along: 0.5, side: 1 },
  { along: 0.5, side: -1 },
  { along: 0.38, side: 1 },
  { along: 0.62, side: 1 },
  { along: 0.38, side: -1 },
  { along: 0.62, side: -1 },
];

/** The room between a text and its link, a Core, or another link. */
const GAP = 7;

/** @returns the middle of a text at a spot beside a link. */
export const placeAt = (
  [a, b]: Segment,
  { along, side }: Spot,
  size: dimensions.Dimensions,
): xy.XY => {
  const [x, y] = [b.x - a.x, b.y - a.y];
  const length = Math.max(1, Math.hypot(x, y));
  // The first side is the upper one, whichever way the link goes.
  const turn = x < 0 || (x === 0 && y < 0) ? -side : side;
  const normal = { x: (turn * y) / length, y: (turn * -x) / length };
  const off =
    (Math.abs(normal.x) * size.width + Math.abs(normal.y) * size.height) / 2 + GAP;
  return {
    x: a.x + x * along + normal.x * off,
    y: a.y + y * along + normal.y * off,
  };
};

const nearestOn = ([a, b]: Segment, p: xy.XY): xy.XY => {
  const [x, y] = [b.x - a.x, b.y - a.y];
  const square = x * x + y * y;
  if (square === 0) return a;
  const part = ((p.x - a.x) * x + (p.y - a.y) * y) / square;
  const along = Math.max(0, Math.min(1, part));
  return { x: a.x + x * along, y: a.y + y * along };
};

/** @returns how far a text is from a point, or a negative number when it covers it. */
const roomTo = (at: xy.XY, size: dimensions.Dimensions, p: xy.XY): number => {
  const x = Math.abs(p.x - at.x) - size.width / 2;
  const y = Math.abs(p.y - at.y) - size.height / 2;
  return x < 0 && y < 0 ? Math.max(x, y) : Math.hypot(Math.max(0, x), Math.max(0, y));
};

/**
 * @returns the spot for the text of a link that stays clear of the Cores and of the
 * other links, or the one with the most room when none does.
 */
export const spotOf = (
  link: Segment,
  size: dimensions.Dimensions,
  cores: xy.XY[],
  others: Segment[],
): Spot => {
  let best = SPOTS[0];
  let most = -Infinity;
  for (const spot of SPOTS) {
    const at = placeAt(link, spot, size);
    let room = GAP;
    for (const core of cores)
      room = Math.min(room, roomTo(at, size, core) - CORE_RADIUS);
    for (const other of others)
      room = Math.min(room, roomTo(at, size, nearestOn(other, at)));
    if (room >= GAP) return spot;
    if (room <= most) continue;
    [best, most] = [spot, room];
  }
  return best;
};
