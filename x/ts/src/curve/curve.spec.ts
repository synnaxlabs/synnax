// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { curve } from "@/curve";

describe("curveZ", () => {
  it("should reject a map curve with an empty range of readings", () => {
    const result = curve.curveZ.safeParse({
      type: "map",
      preScaled: { lower: 1, upper: 1 },
      scaled: { lower: 0, upper: 1 },
    });
    expect(result.success).toBe(false);
  });
  it("should reject a table whose readings do not increase", () => {
    const result = curve.curveZ.safeParse({
      type: "table",
      breakpoints: [
        { preScaled: 1, scaled: 0 },
        { preScaled: 1, scaled: 1 },
      ],
    });
    expect(result.success).toBe(false);
  });
  it("should reject a polynomial with no coefficients", () => {
    expect(curve.curveZ.safeParse({ type: "polynomial", coeffs: [] }).success).toBe(
      false,
    );
  });
  it("should accept a map curve with an inverted range of values", () => {
    const result = curve.curveZ.safeParse({
      type: "map",
      preScaled: { lower: 0, upper: 1 },
      scaled: { lower: 1, upper: 0 },
    });
    expect(result.success).toBe(true);
  });
});
