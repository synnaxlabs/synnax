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

describe("fontString", () => {
  it("should draw numeric text in the tabular face at its weight", () => {
    expect(
      theme.fontString(THEME, { level: "p", weight: 450, variant: "numeric" }),
    ).toMatch(/^ 450 [\d.]+px Inter Tabular, sans-serif$/);
  });

  it("should draw text at a size in pixels", () => {
    expect(theme.fontString(THEME, { size: 40, weight: 400 })).toBe(
      " 400 40.0px Inter Four, sans-serif",
    );
  });

  it("should draw code in the code face", () => {
    expect(theme.fontString(THEME, { level: "p", variant: "code" })).toContain(
      THEME.typography.codeFamily,
    );
  });

  it("should draw a weight below the lightest face in the theme family", () => {
    expect(theme.fontString(THEME, { level: "p", weight: 100 })).toMatch(
      /^ 100 [\d.]+px "Inter Variable", sans-serif$/,
    );
  });

  it("should draw a keyword weight with no face in the theme family", () => {
    expect(theme.fontString(THEME, { level: "p", weight: "normal" })).toMatch(
      /^ normal [\d.]+px "Inter Variable", sans-serif$/,
    );
  });

  it("should draw the bold keyword in the heaviest face", () => {
    expect(theme.fontString(THEME, { level: "p", weight: "bold" })).toContain(
      "Inter Nine,",
    );
  });

  it("should draw a weight past the heaviest face in the heaviest face", () => {
    expect(theme.fontString(THEME, { level: "p", weight: 950 })).toContain(
      "Inter Nine,",
    );
  });
});
