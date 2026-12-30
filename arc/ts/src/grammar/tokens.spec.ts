// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { tokens } from "@/index";

const HEX_COLOR = /^#[0-9a-fA-F]{6}$/;

/** The surfaces that show Arc code in each theme. */
const SURFACES = {
  light: {
    "the Console editor": "#fdfdff",
    "a code block": "#f6f7f9",
    "a selection in the Console": "#add6ff",
    "a selection without the focus": "#e5ebf1",
  },
  dark: {
    "the Console editor": "#040506",
    "a code block": "#0a0b0d",
    "the marked line of the website": "#132034",
    "a selection in the Console": "#264f78",
    "a selection without the focus": "#3a3d41",
  },
};

/** The WCAG relative luminance of a hex color. */
const luminance = (hex: string): number => {
  const channel = (start: number): number => {
    const c = parseInt(hex.slice(start, start + 2), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * channel(1) + 0.7152 * channel(3) + 0.0722 * channel(5);
};

const contrast = (a: string, b: string): number => {
  const [l1, l2] = [luminance(a), luminance(b)];
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
};

describe("tokens", () => {
  it("should give every token type a hex color for each theme", () => {
    for (const token of Object.values(tokens)) {
      expect(token.dark).toMatch(HEX_COLOR);
      expect(token.light).toMatch(HEX_COLOR);
    }
  });

  it("should assign each scope to one token type only", () => {
    const scopes = Object.values(tokens).flatMap((t) => t.scopes);
    expect(new Set(scopes).size).toBe(scopes.length);
  });

  it("should limit every specific scope to the Arc language", () => {
    const scopes = Object.values(tokens).flatMap((t) => t.scopes);
    const generic = new Set(["comment", "constant.numeric"]);
    for (const scope of scopes)
      if (!generic.has(scope)) expect(scope).toMatch(/\.arc$/);
  });

  describe.each(["light", "dark"] as const)("in %s", (theme) => {
    it.each(Object.entries(SURFACES[theme]))(
      "should keep every token readable on %s",
      (_, surface) => {
        const faint = Object.entries(tokens).filter(
          ([, token]) => contrast(token[theme], surface) < 4.5,
        );
        expect(faint.map(([name]) => name)).toEqual([]);
      },
    );
  });
});
