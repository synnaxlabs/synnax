// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";

/** Part is one straight run of a line, between its rounded corners. */
export interface Part {
  /** from and to are the ends of the straight run, clear of any corner. */
  from: xy.XY;
  to: xy.XY;
  /** u is the unit direction from `from` to `to`. */
  u: xy.XY;
  length: number;
  /** angle is the turn of the part in degrees, from -90 up to 90, so glyphs on a part
   * and its reverse look the same. */
  angle: number;
  /** vertex is the line's point at the end of the part, where its next corner turns. */
  vertex: xy.XY;
  /** first and last tell whether the part holds the line's first or last point. */
  first: boolean;
  last: boolean;
}

/** cornerAt returns the radius of the rounded corner at points[i], as Path.rounded
 * draws it. */
const cornerAt = (points: xy.XY[], i: number, radius: number): number =>
  Math.max(
    0,
    Math.min(
      radius,
      xy.distance(points[i - 1], points[i]) / 2,
      xy.distance(points[i], points[i + 1]) / 2,
    ),
  );

const upright = (degrees: number): number => {
  if (degrees > 90) return degrees - 180;
  if (degrees <= -90) return degrees + 180;
  return degrees;
};

/** parts returns the straight runs of a line drawn with corners of the given radius. */
export const parts = (points: xy.XY[], radius: number): Part[] => {
  const out: Part[] = [];
  const last = points.length - 1;
  for (let i = 1; i <= last; i++) {
    const a = points[i - 1];
    const b = points[i];
    const length = xy.distance(a, b);
    if (length === 0) continue;
    const u = xy.scale(xy.sub(b, a), 1 / length);
    const r0 = i > 1 ? cornerAt(points, i - 1, radius) : 0;
    const r1 = i < last ? cornerAt(points, i, radius) : 0;
    out.push({
      from: xy.translate(a, xy.scale(u, r0)),
      to: xy.translate(b, xy.scale(u, -r1)),
      u,
      length: length - r0 - r1,
      angle: upright((Math.atan2(u.y, u.x) * 180) / Math.PI),
      vertex: b,
      first: i === 1,
      last: i === last,
    });
  }
  return out;
};

/** corners returns the path of a line's rounded corners alone. */
export const corners = (points: xy.XY[], radius: number): string => {
  let d = "";
  for (let i = 1; i < points.length - 1; i++) {
    const r = cornerAt(points, i, radius);
    if (r <= 0) continue;
    const b = points[i];
    const from = xy.translate(b, xy.scale(xy.normalize(xy.sub(points[i - 1], b)), r));
    const to = xy.translate(b, xy.scale(xy.normalize(xy.sub(points[i + 1], b)), r));
    d += `M${from.x},${from.y}Q${b.x},${b.y} ${to.x},${to.y}`;
  }
  return d;
};

/** Dash is a dash pattern fitted to one part. */
export interface Dash {
  /** dash and gap are the lengths of ink and of space. */
  dash: number;
  gap: number;
  /** offset starts the pattern halfway into a dash. */
  offset: number;
}

/** STRETCH is how far a fitted pattern may shrink or grow from its own lengths. */
const STRETCH = 0.4;

/**
 * fit scales a dash pattern so a part of the given length holds a whole number of
 * periods, with half a dash at each end. Parts meet at corners, so each corner gets one
 * dash of ink around it.
 * @returns the fitted pattern, or null when the part is too short for one and draws
 * solid.
 */
export const fit = (length: number, dash: number, gap: number): Dash | null => {
  const period = dash + gap;
  const n = Math.round(length / period);
  if (n < 1) return null;
  const k = length / (n * period);
  if (Math.abs(k - 1) > STRETCH) return null;
  return { dash: dash * k, gap: gap * k, offset: (dash * k) / 2 };
};

/** Span is a stretch of a part from its start, as [from, to]. */
export type Span = [number, number];

/** free returns the spans of a part of the given length that no rest covers. */
export const free = (length: number, rests: Span[]): Span[] => {
  const sorted = rests
    .map(([a, b]): Span => [Math.max(0, a), Math.min(length, b)])
    .filter(([a, b]) => b > a)
    .sort((x, y) => x[0] - y[0]);
  const out: Span[] = [];
  let at = 0;
  for (const [a, b] of sorted) {
    if (a > at) out.push([at, a]);
    at = Math.max(at, b);
  }
  if (at < length) out.push([at, length]);
  return out;
};

/** ROOM is the least space a span keeps around its glyphs, beyond their extent. */
const ROOM = 4;

/**
 * spread returns the centers of glyphs spaced evenly through a span, near `step` apart,
 * with half a step at each end.
 * @param extent - is the length one glyph takes along the line.
 */
export const spread = ([a, b]: Span, extent: number, step: number): number[] => {
  const room = b - a;
  if (room < extent + ROOM) return [];
  let n = Math.max(1, Math.round(room / step));
  while (n > 1 && room / n < extent + ROOM) n--;
  const s = room / n;
  return Array.from({ length: n }, (_, i) => a + s * (i + 0.5));
};

/**
 * ribs returns the path of short lines across a tube, `spacing` apart and centered on
 * each part, clear of the line's ends and corners.
 * @param half - is how far each rib reaches from the center of the tube.
 * @param ends - are the lengths at the line's first and last ends that hold no rib.
 */
export const ribs = (
  points: xy.XY[],
  radius: number,
  half: number,
  spacing: number,
  [head, tail]: [number, number],
): string => {
  let d = "";
  for (const p of parts(points, radius)) {
    const lo = p.first ? head : 0;
    const hi = p.length - (p.last ? tail : 0);
    const n = Math.floor((hi - lo) / spacing);
    if (n < 1) continue;
    const start = lo + (hi - lo - (n - 1) * spacing) / 2;
    const normal = { x: -p.u.y * half, y: p.u.x * half };
    for (let k = 0; k < n; k++) {
      const c = xy.translate(p.from, xy.scale(p.u, start + k * spacing));
      d += `M${c.x - normal.x},${c.y - normal.y}L${c.x + normal.x},${c.y + normal.y}`;
    }
  }
  return d;
};
