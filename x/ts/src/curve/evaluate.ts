// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Breakpoint, Curve } from "@/curve/types.gen";

/**
 * @returns the value of reading on the straight lines between points, which holds the
 * first or the last value outside of them.
 */
const interpolate = (points: Breakpoint[], reading: number): number => {
  const first = points[0];
  const last = points[points.length - 1];
  if (reading <= first.preScaled) return first.scaled;
  if (reading >= last.preScaled) return last.scaled;
  const i = points.findIndex(({ preScaled }) => preScaled > reading);
  // Only NaN is on no line.
  if (i < 0) return reading;
  const [lo, hi] = [points[i - 1], points[i]];
  const t = (reading - lo.preScaled) / (hi.preScaled - lo.preScaled);
  return lo.scaled + t * (hi.scaled - lo.scaled);
};

/**
 * @param c - A curve that its schema accepts.
 * @returns the value of the reading on the curve, NaN for a NaN reading.
 */
export const evaluate = (c: Curve, reading: number): number => {
  switch (c.type) {
    case "linear":
      return c.slope * reading + c.offset;
    case "map": {
      const { preScaled: from, scaled: to } = c;
      const t = (reading - from.lower) / (from.upper - from.lower);
      return t * (to.upper - to.lower) + to.lower;
    }
    case "table":
      return interpolate(c.breakpoints, reading);
    case "polynomial":
      return c.coeffs.reduceRight((value, coeff) => value * reading + coeff, 0);
  }
};
