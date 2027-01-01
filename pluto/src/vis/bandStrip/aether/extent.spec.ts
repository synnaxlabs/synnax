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
