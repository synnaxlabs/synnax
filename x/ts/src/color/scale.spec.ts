// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { color } from "@/color";

const band = (
  key: string,
  threshold: number,
  c: color.Color,
  normal = false,
): color.Band => ({ key, threshold, color: c, flashing: false, normal });

const LOW = band("low", 0, [0, 0, 0, 255]);
const HIGH = band("high", 100, [200, 100, 0, 255]);
const GOOD = band("good", 100, [0, 200, 0, 255], true);
const PLAIN = band("plain", 0, color.TRANSPARENT);

describe("sortBands", () => {
  it("should order the bands by threshold and leave its input as it was", () => {
    const bands = [HIGH, LOW];
    expect(color.sortBands(bands)).toEqual([LOW, HIGH]);
    expect(bands).toEqual([HIGH, LOW]);
  });
});

describe("isOpenBelow", () => {
  it.each<[string, color.Band[], boolean]>([
    ["an off-nominal band under a normal one", [LOW, GOOD], true],
    ["only off-nominal bands", [LOW, HIGH], false],
    ["a normal band at the bottom", [GOOD, { ...HIGH, threshold: 200 }], false],
    ["a band with no color at the bottom", [PLAIN, GOOD], false],
    ["no bands", [], false],
  ])(
    "should tell whether the lowest band has no low end with %s",
    (_, bands, expected) => {
      expect(color.isOpenBelow(bands)).toBe(expected);
    },
  );
});

describe("matchScale", () => {
  const bands = [LOW, HIGH];

  it.each([
    [0, LOW],
    [99.99, LOW],
    [100, HIGH],
    [Infinity, HIGH],
  ])("should match %d to the band that owns it", (value, expected) => {
    const match = color.matchScale({ bands, smooth: false }, value);
    expect(match).toEqual({ band: expected, color: expected.color });
  });

  it.each([-1, NaN])("should match %d to nothing", (value) => {
    expect(color.matchScale({ bands, smooth: false }, value)).toBeNull();
  });

  it.each([false, true])(
    "should match a value under a low limit to the lowest band with smooth %s",
    (smooth) => {
      const scale = { bands: [LOW, GOOD], smooth };
      expect(color.matchScale(scale, -1)).toEqual({ band: LOW, color: LOW.color });
      expect(color.matchScale(scale, NaN)).toBeNull();
    },
  );

  it("should match nothing with no bands", () => {
    expect(color.matchScale({ bands: [], smooth: true }, 1)).toBeNull();
  });

  it("should blend toward the next band when smooth", () => {
    expect(color.matchScale({ bands, smooth: true }, 25)).toEqual({
      band: LOW,
      color: [50, 25, 0, 255],
    });
  });

  it("should hold the color of the last band when smooth", () => {
    const match = color.matchScale({ bands, smooth: true }, 500);
    expect(match).toEqual({ band: HIGH, color: HIGH.color });
  });
});
