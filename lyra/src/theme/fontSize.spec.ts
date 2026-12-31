// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { theme } from "@/theme";

const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);

describe("fontSize", () => {
  it.each([
    ["h1", 33],
    ["h5", 14],
    ["p", 13],
    ["tiny", 11],
  ] as const)("should be the size of %s in pixels", (level, expected) => {
    expect(theme.fontSize(THEME, level)).toBeCloseTo(expected, 5);
  });
});
