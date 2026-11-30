// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";

import type { Crossings } from "@/schematic/edge/common/lines/crossings";

/** Tube is the drawn center line of one line and its full width. */
export interface Tube {
  key: string;
  points: xy.XY[];
  width: number;
}

/** Hub is a point where two or more tubes end, drawn as one joint. */
export interface Hub {
  at: xy.XY;
  /** tube is the widest tube that ends at the hub. */
  tube: Tube;
}

const keyOf = (p: xy.XY): string => `${Math.round(p.x * 2)},${Math.round(p.y * 2)}`;

/** hubs finds the points where two or more tubes end. */
export const hubs = (tubes: Tube[]): Hub[] => {
  const ends = new Map<string, Hub & { n: number }>();
  for (const tube of tubes) {
    if (tube.points.length < 2) continue;
    for (const at of [tube.points[0], tube.points[tube.points.length - 1]]) {
      const k = keyOf(at);
      const prev = ends.get(k);
      if (prev == null) ends.set(k, { at, tube, n: 1 });
      else {
        prev.n++;
        if (tube.width > prev.tube.width) prev.tube = tube;
      }
    }
  }
  return [...ends.values()]
    .filter((h) => h.n > 1)
    .map(({ at, tube }) => ({ at, tube }));
};

const nearest = (points: xy.XY[], at: xy.XY): { u: xy.XY; d: number } => {
  let best = { u: { x: 1, y: 0 }, d: Infinity };
  for (let i = 1; i < points.length; i++) {
    const a = points[i - 1];
    const b = points[i];
    const len = xy.distance(a, b);
    if (len === 0) continue;
    const u = xy.scale(xy.sub(b, a), 1 / len);
    const s = Math.max(0, Math.min(len, xy.dot(xy.sub(at, a), u)));
    const d = xy.distance(at, xy.translate(a, xy.scale(u, s)));
    if (d < best.d) best = { u, d };
  }
  return best;
};

/** GAP is the clear space on each side of a line where it bridges another. */
export const GAP = 3;

/**
 * bridge returns the outline of the patch where `over` passes over another line. The
 * patch cuts the other line, `GAP` clear of each side of `over`, and holds only `over`
 * inside it. Its sides run along both lines, so it fits a crossing at any angle.
 */
export const bridge = (
  over: Tube,
  { at, under, direction }: Crossings.Bridge,
): string => {
  const { u } = nearest(over.points, at);
  const n = { x: -u.y, y: u.x };
  // m points across the line passed over, on the side u points to, so every patch winds
  // the same way.
  const across = { x: -direction.y, y: direction.x };
  const m = xy.dot(across, u) < 0 ? xy.scale(across, -1) : across;
  const a = under / 2 + 1;
  const b = over.width / 2 + GAP;
  const c = (sa: number, sb: number): string => {
    const along = (sa * a - sb * b * xy.dot(m, n)) / xy.dot(m, u);
    const p = xy.translate(at, xy.scale(u, along), xy.scale(n, sb * b));
    return `${p.x},${p.y}`;
  };
  return `M${c(-1, -1)}L${c(1, -1)}L${c(1, 1)}L${c(-1, 1)}Z`;
};
