// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Scale } from "@/scale";

describe("fits", () => {
  it.each([
    ["the same unit", "°C", "°C", true],
    ["the same unit typed another way", "degC", "°C", true],
    ["the unit that NI calls pounds", "lbf", "lb", true],
    ["an input whose unit nobody stated", "V", "", true],
    ["a scale with no raw unit", "", "V", true],
    ["text that names no unit", "divisions", "mV/V", true],
    ["another size", "mV", "V", false],
    ["another quantity", "V", "mA", false],
  ])("should compare a scale with %s", (_, rawUnit, unit, expected) => {
    expect(Scale.fits({ rawUnit }, unit)).toBe(expected);
  });
});
