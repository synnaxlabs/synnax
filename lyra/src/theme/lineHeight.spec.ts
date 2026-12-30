// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { text } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { theme } from "@/theme";

const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);

describe("lineHeight", () => {
  it.each(text.LEVELS)("should be the line height of %s at its size", (level) => {
    const { size, lineHeight } = THEME.typography[level];
    const { base } = THEME.sizes;
    expect(theme.lineHeight(THEME, size * base)).toBe(lineHeight * base);
  });

  it.each([
    ["between two levels", 18.5, 27.75],
    ["below the smallest level", 8.8, 11.2],
    ["above the largest level", 66, 99],
  ])("should scale %s", (_, size, expected) => {
    expect(theme.lineHeight(THEME, size)).toBeCloseTo(expected, 5);
  });
});
