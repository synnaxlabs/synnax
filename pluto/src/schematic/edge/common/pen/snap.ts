// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";

/** EPS is the off-axis drift that still counts as a straight part. */
const EPS = 0.5;

/** REACH is how far past the ends of a part its gap still holds. */
const REACH = 40;

/** Target is a line the cursor snaps onto: a vertical line for x, horizontal for y. */
export interface Target {
  /** at is the x of a vertical target, or the y of a horizontal one. */
  at: number;
  /** from is the point a guide runs from. For a gap, it lies on the neighbor. */
  from: xy.XY;
  /** gap is true when the target keeps the standard gap from a neighbor. */
  gap: boolean;
  /** lo and hi bound the other coordinate where a gap holds. */
  lo: number;
  hi: number;
}

export interface Targets {
  x: Target[];
  y: Target[];
}

/** Part is a straight part of a line already drawn. */
export interface Part {
  a: xy.XY;
  b: xy.XY;
  width: number;
}

export interface TargetsParams {
  /** points are the handles and corners to line up with. */
  points: xy.XY[];
  /** parts are the straight parts of other lines, to keep the gap from. */
  parts: Part[];
  /** width is the full width of the line being drawn. */
  width: number;
  /** gap is the clear space between the sides of two lines side by side. */
  gap: number;
}

/** targetsOf returns the lines the cursor snaps onto while a person draws. */
export const targetsOf = ({ points, parts, width, gap }: TargetsParams): Targets => {
  const out: Targets = { x: [], y: [] };
  const any = { lo: -Infinity, hi: Infinity, gap: false };
  for (const p of points) {
    out.x.push({ ...any, at: p.x, from: p });
    out.y.push({ ...any, at: p.y, from: p });
  }
  for (const { a, b, width: w } of parts) {
    const space = (width + w) / 2 + gap;
    if (Math.abs(a.y - b.y) < EPS) {
      const [lo, hi] = [Math.min(a.x, b.x) - REACH, Math.max(a.x, b.x) + REACH];
      for (const s of [-1, 1])
        out.y.push({ at: a.y + s * space, from: a, gap: true, lo, hi });
    } else if (Math.abs(a.x - b.x) < EPS) {
      const [lo, hi] = [Math.min(a.y, b.y) - REACH, Math.max(a.y, b.y) + REACH];
      for (const s of [-1, 1])
        out.x.push({ at: a.x + s * space, from: a, gap: true, lo, hi });
    }
  }
  return out;
};

/** Guide shows one snap: an alignment from a point, or a gap from a neighbor. */
export interface Guide {
  from: xy.XY;
  to: xy.XY;
  gap: boolean;
}

export interface Snapped {
  at: xy.XY;
  guides: Guide[];
}

const nearest = (
  v: number,
  other: number,
  ts: Target[],
  pull: number,
): Target | null => {
  let best: Target | null = null;
  for (const t of ts) {
    if (other < t.lo || other > t.hi) continue;
    const d = Math.abs(t.at - v);
    if (d <= pull && (best == null || d < Math.abs(best.at - v))) best = t;
  }
  return best;
};

/** snap pulls p onto the nearest target on each axis within pull, and returns a guide
 * for each snap from another point. A snap onto the point itself has no guide. */
export const snap = (p: xy.XY, targets: Targets, pull: number): Snapped => {
  const tx = nearest(p.x, p.y, targets.x, pull);
  const ty = nearest(p.y, p.x, targets.y, pull);
  const at = { x: tx?.at ?? p.x, y: ty?.at ?? p.y };
  const guides: Guide[] = [];
  if (tx != null)
    guides.push(
      tx.gap
        ? { from: { x: tx.from.x, y: at.y }, to: at, gap: true }
        : { from: tx.from, to: at, gap: false },
    );
  if (ty != null)
    guides.push(
      ty.gap
        ? { from: { x: at.x, y: ty.from.y }, to: at, gap: true }
        : { from: ty.from, to: at, gap: false },
    );
  return { at, guides: guides.filter(({ from, to }) => !xy.equals(from, to)) };
};
