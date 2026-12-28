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
  if (Number.isNaN(reading)) return reading;
  let lo: Breakpoint | undefined;
  for (const hi of points) {
    if (reading <= hi.preScaled) {
      if (lo == null) return hi.scaled;
      const t = (reading - lo.preScaled) / (hi.preScaled - lo.preScaled);
      return lo.scaled + t * (hi.scaled - lo.scaled);
    }
    lo = hi;
  }
  return lo?.scaled ?? NaN;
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
