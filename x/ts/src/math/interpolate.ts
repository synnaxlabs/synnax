// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@/spatial";

/**
 * Reads a curve of points at x: on a straight line between two points, and past the
 * first or the last point at the ratio of y to x of that point.
 * @param points - At least one point, in ascending order of x. No x is zero.
 */
export const interpolate = (
  points: readonly Readonly<xy.Couple>[],
  x: number,
): number => {
  const i = points.findIndex(([px]) => px >= x);
  if (i <= 0) {
    const [px, py] = points[i === 0 ? 0 : points.length - 1];
    return (x * py) / px;
  }
  const [[x0, y0], [x1, y1]] = [points[i - 1], points[i]];
  return y1 - ((x1 - x) * (y1 - y0)) / (x1 - x0);
};
