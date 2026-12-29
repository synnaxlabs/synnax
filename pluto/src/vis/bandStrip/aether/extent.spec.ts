// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { bandStrip } from "@/vis/bandStrip/aether";

type Kind = "bad" | "normal" | "plain";

const band = (threshold: number, kind: Kind = "bad"): color.Band => ({
  key: `${threshold}`,
  threshold,
  color: kind === "plain" ? color.TRANSPARENT : color.construct("#ff0000"),
  flashing: false,
  normal: kind === "normal",
});

const LOW = [band(0), band(20, "normal")];
const LOW_AND_HIGH = [band(0), band(35, "normal"), band(135)];
const HIGH = [band(80), band(100)];

describe("extent", () => {
  it.each<[string, color.Band[], number, number]>([
    ["start at 0 when no threshold is below it", HIGH, 0, 125],
    ["cover one threshold", [band(100)], 0, 125],
    ["leave room above a threshold at 0", [band(0)], 0, 0.25],
    ["cover something with no bands", [], 0, 0.25],
    ["leave room around thresholds under 0", [band(-20), band(80)], -55, 115],
    ["leave room around one threshold under 0", [band(-20)], -40, 0],
    ["reach past a low and a high limit", LOW_AND_HIGH, 0, 170],
    [
      "ignore the threshold of a band under a low limit",
      [band(-900), band(20, "normal")],
      0,
      40,
    ],
    ["reach past two low limits", [band(-900), ...LOW], -7, 27],
    ["reach as far past one low limit as it is from 0", LOW, 0, 40],
    ["reach past a low limit at 0", [band(-5), band(0, "normal")], -1, 1],
    [
      "start at 0 when the lowest band is normal",
      [band(0, "normal"), band(80)],
      0,
      100,
    ],
  ])("should %s", (_, bands, lower, upper) => {
    const extent = bandStrip.extent(bands);
    expect(extent.lower).toBeCloseTo(lower);
    expect(extent.upper).toBeCloseTo(upper);
  });
});

describe("position", () => {
  it.each([
    [-5, 0],
    [0, 0],
    [50, 0.25],
    [200, 1],
    [Infinity, 1],
    [-Infinity, 0],
  ])("should put %d at %d of the extent", (value, expected) => {
    expect(bandStrip.position({ lower: 0, upper: 200 }, value)).toBe(expected);
  });
});

describe("pastEnd", () => {
  it.each<[number, "lower" | "upper" | null]>([
    [100, null],
    [0, null],
    [-3, null],
    [-5, "lower"],
    [203, null],
    [205, "upper"],
    [-Infinity, "lower"],
    [Infinity, "upper"],
  ])("should tell which end %d is past", (value, expected) => {
    expect(bandStrip.pastEnd({ lower: 0, upper: 200 }, value)).toBe(expected);
  });
});

describe("isOpenBelow", () => {
  it.each<[string, color.Band[], boolean]>([
    ["an off-nominal band under a normal one", LOW, true],
    ["only off-nominal bands", HIGH, false],
    ["a normal band at the bottom", [band(0, "normal"), band(80)], false],
    [
      "a band with no color at the bottom",
      [band(0, "plain"), band(20, "normal")],
      false,
    ],
    ["no bands", [], false],
  ])(
    "should tell whether the lowest band has no low end with %s",
    (_, bands, expected) => {
      expect(bandStrip.isOpenBelow(bands)).toBe(expected);
    },
  );
});

describe("zones", () => {
  it("should cover each band up to the next", () => {
    const [low, high] = bandStrip.zones(HIGH);
    expect(low).toMatchObject({ band: HIGH[0], lower: 0.64, upper: 0.8 });
    expect(high).toMatchObject({ band: HIGH[1], lower: 0.8, upper: 1 });
  });

  it("should start the lowest band at the low end when it has no low end", () => {
    const bands = [band(10), band(20, "normal")];
    const [low, normal] = bandStrip.zones(bands);
    expect(low).toMatchObject({ lower: 0, upper: 0.5 });
    expect(normal).toMatchObject({ lower: 0.5, upper: 1 });
  });
});

describe("nominalZones", () => {
  it.each<[string, color.Band[], [number, number][]]>([
    ["the normal band", LOW, [[0.5, 1]]],
    [
      "each normal band",
      [band(0, "normal"), band(20), band(40, "normal"), band(80)],
      [
        [0, 0.2],
        [0.4, 0.8],
      ],
    ],
    ["the part below the first limit with no normal band", HIGH, [[0, 0.64]]],
    ["a band with no color under a limit", [band(0, "plain"), band(80)], [[0, 0.8]]],
    [
      "a band with no color between limits",
      [band(0), band(20, "plain"), band(80)],
      [[0.2, 0.8]],
    ],
    [
      "the part below the first band beside a normal one",
      [band(20, "normal"), band(80)],
      [
        [0, 0.2],
        [0.2, 0.8],
      ],
    ],
    ["nothing when bands with a color cover the strip", [band(0), band(80)], []],
  ])("should hold %s", (_, bands, expected) => {
    expect(
      bandStrip.nominalZones(bands).map(({ lower, upper }) => [lower, upper]),
    ).toEqual(expected);
  });
});
