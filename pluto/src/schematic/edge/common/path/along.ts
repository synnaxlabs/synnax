// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, xy } from "@synnaxlabs/x";

/** lengthOf returns the length of a path through points. */
export const lengthOf = (points: xy.XY[]): number => {
  let total = 0;
  for (let i = 1; i < points.length; i++)
    total += xy.distance(points[i - 1], points[i]);
  return total;
};

/** Nearest is the point of a path nearest another point. */
export interface Nearest {
  /** part is the index of the part that holds the point, from points[part]. */
  part: number;
  /** at is the length along the path to the point. */
  at: number;
}

/** nearest returns the point of a path nearest p, or null when no part of the path has
 * a length. */
export const nearest = (points: xy.XY[], p: xy.XY): Nearest | null => {
  let near = Infinity;
  let found: Nearest | null = null;
  let walked = 0;
  for (let i = 1; i < points.length; i++) {
    const [a, b] = [points[i - 1], points[i]];
    const len = xy.distance(a, b);
    if (len === 0) continue;
    const t = bounds.clamp(
      bounds.DECIMAL,
      xy.dot(xy.sub(p, a), xy.sub(b, a)) / len ** 2,
    );
    const d = xy.distance(p, xy.lerp(a, b, t));
    if (d < near) {
      near = d;
      found = { part: i - 1, at: walked + t * len };
    }
    walked += len;
  }
  return found;
};

/** pointAt returns the point a length d along a path from its first point. A length
 * past either end returns that end. */
export const pointAt = (points: xy.XY[], d: number): xy.XY => {
  let left = Math.max(d, 0);
  for (let i = 1; i < points.length; i++) {
    const [a, b] = [points[i - 1], points[i]];
    const len = xy.distance(a, b);
    if (left <= len) return len === 0 ? a : xy.lerp(a, b, left / len);
    left -= len;
  }
  return points[points.length - 1];
};
