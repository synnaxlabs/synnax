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

const IDENTITY: Point[] = [
  [0, 0],
  [10, 10],
];

/**
 * @returns two or more points that a curve goes through. An unfinished table gives the
 * points of a curve that changes nothing.
 */
const pointsOf = (c: curve.Curve): Point[] => {
  switch (c.type) {
    case "map":
      return [
        [c.preScaled.lower, c.scaled.lower],
        [c.preScaled.upper, c.scaled.upper],
      ];
    case "table":
      if (c.breakpoints.length < 2) return IDENTITY;
      return c.breakpoints
        .map(({ preScaled, scaled }): Point => [preScaled, scaled])
        .sort(([a], [b]) => a - b);
    case "linear":
      return IDENTITY.map(([r]) => [r, c.slope * r + c.offset]);
    case "polynomial":
      return IDENTITY.map(([r]) => [
        r,
        c.coeffs.reduceRight((sum, coeff) => sum * r + coeff, 0),
      ]);
  }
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
