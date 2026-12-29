// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { unit } from "@/unit";

describe("unit", () => {
  describe("differ", () => {
    it.each([
      ["one unit", "psi", "psi", false],
      ["two ways to write one unit", "degC", "°C", false],
      ["a unit with space around it", " bar ", "bar", false],
      ["the two characters for micro", "\u03bcm", "µm", false],
      ["the two characters for ohm", "\u2126", "Ω", false],
      ["a power with a caret", "m/s^2", "m/s²", false],
      ["capitals, as a PLC writes them", "PSIG", "psig", false],
      ["capitals that two units share", "MPA", "psi", false],
      ["two units of one size", "KB", "KiB", false],
      ["two sizes", "psi", "bar", true],
      ["two sizes that only case tells apart", "mPa", "MPa", true],
      ["one size from two zeros", "°C", "K", true],
      ["one factor of two kinds", "psi", "psig", true],
      ["a unit and text that names none", "V", "counts of the bridge", false],
      ["a unit and a letter that can mean two", "V", "C", false],
      ["a unit and empty text", "V", "", false],
      ["a pound and a pound of force", "lb", "lbf", false],
      ["a pound and a newton", "lb", "N", true],
      ["a gram and a standard gravity", "g", "g₀", false],
      ["a gram and a volt", "g", "V", true],
    ])("should compare %s", (_, a, b, expected) => {
      expect(unit.differ(a, b)).toBe(expected);
      expect(unit.differ(b, a)).toBe(expected);
    });
  });
});
