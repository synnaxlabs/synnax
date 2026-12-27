// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { curve } from "@synnaxlabs/x";

type Point = [reading: number, value: number];

/** @returns the value that a reading becomes. A table clips outside its points. */
const apply = (c: curve.Curve, reading: number): number => {
  switch (c.type) {
    case "linear":
      return c.slope * reading + c.offset;
    case "map": {
      const { preScaled: from, scaled: to } = c;
      const share = (reading - from.lower) / (from.upper - from.lower);
      return to.lower + share * (to.upper - to.lower);
    }
    case "table": {
      const points = c.breakpoints;
      const above = points.findIndex(({ preScaled }) => preScaled >= reading);
      if (above === 0) return points[0].scaled;
      if (above === -1) return points[points.length - 1].scaled;
      const [a, b] = [points[above - 1], points[above]];
      const share = (reading - a.preScaled) / (b.preScaled - a.preScaled);
      return a.scaled + share * (b.scaled - a.scaled);
    }
    case "polynomial":
      return c.coeffs.reduceRight((sum, coeff) => sum * reading + coeff, 0);
  }
};

/** @returns the points that stand for a curve when it changes its kind. */
const pointsOf = (c: curve.Curve): Point[] => {
  if (c.type === "table")
    return c.breakpoints.map(({ preScaled, scaled }) => [preScaled, scaled]);
  const [lower, upper] =
    c.type === "map" ? [c.preScaled.lower, c.preScaled.upper] : [0, 10];
  return [lower, upper].map((r) => [r, apply(c, r)]);
};

// Twelve digits drop the noise that a division leaves, such as 125.00000000000001.
const tidy = (n: number): number => Number(n.toPrecision(12));

/** @returns the curve as another kind, through the same points where it can be. */
export const convert = (c: curve.Curve, kind: curve.Type): curve.Curve => {
  if (c.type === kind) return c;
  const points = pointsOf(c);
  const [[r1, v1], [r2, v2]] = [points[0], points[points.length - 1]];
  const slope = r1 === r2 ? 0 : tidy((v2 - v1) / (r2 - r1));
  const offset = tidy(v1 - slope * r1);
  switch (kind) {
    case "linear":
      return { type: "linear", slope, offset };
    case "polynomial":
      return { type: "polynomial", coeffs: [offset, slope] };
    case "table":
      return {
        type: "table",
        breakpoints: points.map(([preScaled, scaled]) => ({
          preScaled,
          scaled: tidy(scaled),
        })),
      };
    case "map":
      return {
        type: "map",
        preScaled: { lower: r1, upper: r2 },
        scaled: { lower: tidy(v1), upper: tidy(v2) },
      };
  }
};
