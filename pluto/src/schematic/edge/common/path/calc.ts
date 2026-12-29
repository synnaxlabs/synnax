// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";

/** RADIUS is the default corner radius, in pixels. */
const RADIUS = 6;

/** radiusAt returns the radius that rounded draws the corner at points[i] with. */
export const radiusAt = (points: xy.XY[], i: number, radius: number): number =>
  Math.min(
    radius,
    xy.distance(points[i - 1], points[i]) / 2,
    xy.distance(points[i], points[i + 1]) / 2,
  );

/** inward returns the point `by` along the segment from `from` toward `to`. */
const inward = (from: xy.XY, to: xy.XY, by: number): xy.XY =>
  by === 0 || xy.equals(from, to)
    ? from
    : xy.translate(from, xy.scale(xy.normalize(xy.sub(to, from)), by));

/**
 * rounded builds an SVG path through coords that rounds each corner with a quadratic
 * curve of the given radius. A corner between short runs rounds less, so a curve never
 * takes more than half of a run.
 *
 * trim moves the start and the end of the path along their segments, inward for a
 * positive length and outward for a negative one. It never changes a corner, and it
 * stops at the start of the nearest corner's curve.
 */
export const rounded = (
  coords: xy.XY[],
  radius: number = RADIUS,
  [head, tail]: [number, number] = [0, 0],
): string => {
  if (coords.length === 0) return "";
  if (coords.length === 1) return `M${coords[0].x},${coords[0].y}`;
  const n = coords.length;
  const span = (i: number, j: number): number => xy.distance(coords[i], coords[j]);
  // An end moves at most to the curve of the corner nearest it. On a path with no
  // corner, the start moves first and the end stops where the start is.
  const headRoom =
    n > 2 ? span(0, 1) - radiusAt(coords, 1, radius) : span(0, 1) - Math.max(0, tail);
  const headBy = Math.min(head, headRoom);
  const tailRoom =
    n > 2
      ? span(n - 1, n - 2) - radiusAt(coords, n - 2, radius)
      : span(0, 1) - Math.max(0, headBy);
  const start = inward(coords[0], coords[1], headBy);
  const end = inward(coords[n - 1], coords[n - 2], Math.min(tail, tailRoom));
  let path = `M${start.x},${start.y}`;
  for (let i = 1; i < n - 1; i++) {
    const a = coords[i - 1];
    const b = coords[i];
    const c = coords[i + 1];
    const r = radiusAt(coords, i, radius);
    if (r <= 0) {
      path += `L${b.x},${b.y}`;
      continue;
    }
    const from = xy.translate(b, xy.scale(xy.normalize(xy.sub(a, b)), r));
    const to = xy.translate(b, xy.scale(xy.normalize(xy.sub(c, b)), r));
    path += `L${from.x},${from.y}Q${b.x},${b.y} ${to.x},${to.y}`;
  }
  return `${path}L${end.x},${end.y}`;
};
