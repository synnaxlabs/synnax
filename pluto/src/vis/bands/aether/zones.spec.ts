// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bounds, color, type endpoints } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { bands } from "@/vis/bands/aether";

type Kind = "bad" | "normal" | "plain";

const band = (threshold: number, kind: Kind = "bad"): color.Band => ({
  key: `${threshold}`,
  threshold,
  color: kind === "plain" ? color.TRANSPARENT : color.construct("#ff0000"),
  flashing: false,
  normal: kind === "normal",
});

const LOW = [band(0), band(20, "normal")];
const HIGH = [band(80), band(100)];

describe("position", () => {
  it.each([
    [-5, 0],
    [0, 0],
    [50, 0.25],
    [200, 1],
    [Infinity, 1],
    [-Infinity, 0],
  ])("should put %d at %d of the track", (value, expected) => {
    expect(bands.position({ lower: 0, upper: 200 }, value)).toBe(expected);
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
    expect(bands.pastEnd({ lower: 0, upper: 200 }, value)).toBe(expected);
  });
});

describe("zones", () => {
  it("should cover each band up to the next", () => {
    const [low, high] = bands.zones(HIGH, { lower: 0, upper: 125 });
    expect(low).toMatchObject({ band: HIGH[0], lower: 0.64, upper: 0.8 });
    expect(high).toMatchObject({ band: HIGH[1], lower: 0.8, upper: 1 });
  });

  it("should start the lowest band at the low end when it has no low end", () => {
    const sorted = [band(10), band(20, "normal")];
    const [low, normal] = bands.zones(sorted, { lower: 0, upper: 40 });
    expect(low).toMatchObject({ lower: 0, upper: 0.5 });
    expect(normal).toMatchObject({ lower: 0.5, upper: 1 });
  });
});

describe("a track from high to low", () => {
  const ENDS: endpoints.Endpoints = { lower: 100, upper: -100 };

  it.each([
    [100, 0],
    [50, 0.25],
    [-100, 1],
    [-Infinity, 1],
    [Infinity, 0],
  ])("should put %d at %d of the track", (value, expected) => {
    expect(bands.position(ENDS, value)).toBeCloseTo(expected);
  });

  it("should be past the end that the value left", () => {
    expect(bands.pastEnd(ENDS, 110)).toBe("lower");
    expect(bands.pastEnd(ENDS, -110)).toBe("upper");
    expect(bands.pastEnd(ENDS, -101)).toBeNull();
  });

  it("should turn the zones around", () => {
    const [low, high] = bands.zones([band(0), band(50)], ENDS);
    expect(low).toMatchObject({ lower: 0.25, upper: 0.5 });
    expect(high).toMatchObject({ lower: 0, upper: 0.25 });
  });
});

describe("a track with two equal ends", () => {
  const ENDS: endpoints.Endpoints = { lower: 5, upper: 5 };

  it("should hold each value at the start, never past an end", () => {
    expect(bands.position(ENDS, 90)).toBe(0);
    expect(bands.pastEnd(ENDS, 90)).toBeNull();
  });
});

describe("nominalZones", () => {
  const ENDS: endpoints.Endpoints = { lower: 0, upper: 100 };

  it.each<[string, color.Band[], [number, number][]]>([
    ["the normal band", LOW, [[0.2, 1]]],
    [
      "each normal band",
      [band(0, "normal"), band(20), band(40, "normal"), band(80)],
      [
        [0, 0.2],
        [0.4, 0.8],
      ],
    ],
    ["the part below the first limit with no normal band", HIGH, [[0, 0.8]]],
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
    ["nothing when bands with a color cover the track", [band(0), band(80)], []],
  ])("should hold %s", (_, sorted, expected) => {
    expect(
      bands.nominalZones(sorted, ENDS).map(({ lower, upper }) => [lower, upper]),
    ).toEqual(expected);
  });
});

describe("unownedZone", () => {
  const ENDS: endpoints.Endpoints = { lower: 0, upper: 100 };

  it.each<[string, color.Band[], endpoints.Endpoints, bounds.Bounds | null]>([
    ["the part below the lowest band", HIGH, ENDS, { lower: 0, upper: 0.8 }],
    [
      "the same part from high to low",
      HIGH,
      { lower: 100, upper: 0 },
      { lower: 0.2, upper: 1 },
    ],
    ["the whole track with no bands", [], ENDS, { lower: 0, upper: 1 }],
    ["nothing when the lowest band has no low end", LOW, ENDS, null],
    ["nothing when the bands start at the low end", [band(0)], ENDS, null],
  ])("should be %s", (_, sorted, ends, expected) => {
    expect(bands.unownedZone(sorted, ends)).toEqual(expected);
  });
});
