// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { math } from "@/math";

describe("interpolate", () => {
  const points = [
    [10, 20],
    [20, 30],
    [40, 90],
  ] as const;

  it.each([
    ["at a point", 20, 30],
    ["between the first two points", 15, 25],
    ["between the last two points", 30, 60],
    ["at the ratio of the first point before it", 5, 10],
    ["at the ratio of the last point past it", 80, 180],
  ])("should read the curve %s", (_, x, expected) =>
    expect(math.interpolate(points, x)).toBe(expected),
  );

  it("should keep one ratio on a curve of one point", () => {
    expect([1, 4, 8].map((x) => math.interpolate([[4, 6]], x))).toEqual([1.5, 6, 12]);
  });

  it("should return NaN with no points", () => {
    expect(math.interpolate([], 1)).toBeNaN();
  });
});
