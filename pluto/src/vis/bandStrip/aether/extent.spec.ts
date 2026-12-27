// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { bandStrip } from "@/vis/bandStrip/aether";

const at = (...thresholds: number[]): color.Band[] =>
  thresholds.map((threshold, i) => ({
    key: `${i}`,
    threshold,
    color: [0, 0, 0, 255],
    flashing: false,
    normal: false,
  }));

describe("extent", () => {
  it.each<[string, number[], number, number]>([
    ["start at 0 when no threshold is below it", [80, 100], 0, 125],
    ["cover one threshold", [100], 0, 125],
    ["leave room below a threshold under 0", [-20, 60], -40, 85],
    ["leave room around one threshold under 0", [-20], -25, -18.75],
    ["leave room above a threshold at 0", [0], 0, 0.25],
    ["cover something with no bands", [], 0, 0.25],
  ])("should %s", (_, thresholds, lower, upper) => {
    expect(bandStrip.extent(at(...thresholds))).toEqual({ lower, upper });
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
