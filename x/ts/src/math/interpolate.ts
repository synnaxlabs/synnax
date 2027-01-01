// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@/spatial";

type Point = Readonly<xy.Couple>;

/**
 * Reads a curve of points at x: on a straight line between two points, and past the
 * first or the last point at the ratio of y to x of that point.
 * @param points - The points in ascending order of x. No x is zero.
 * @returns NaN when there are no points.
 */
export const interpolate = (points: readonly Point[], x: number): number => {
  const inRatio = ([px, py]: Point): number => (x * py) / px;
  let below: Point | undefined;
  for (const above of points) {
    const [x1, y1] = above;
    if (x <= x1) {
      if (below == null) return inRatio(above);
      const [x0, y0] = below;
      return y1 - ((x1 - x) * (y1 - y0)) / (x1 - x0);
    }
    below = above;
  }
  return below == null ? NaN : inRatio(below);
};
