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

import { theme } from "@/theme";

const LIGHT = theme.themeZ.parse(theme.SYNNAX_LIGHT);
const DARK = theme.themeZ.parse(theme.SYNNAX_DARK);

const lightness = (c: color.Color): number => color.oklch(c)[0];

describe("theme", () => {
  describe("dark", () => {
    it("should be set only on the dark theme", () => {
      expect(LIGHT.dark).toBe(false);
      expect(DARK.dark).toBe(true);
    });
  });

  describe.each([
    ["light", LIGHT],
    ["dark", DARK],
  ])("text contrast in %s", (_, { colors }) => {
    const { gray, primary, primaryText, textOnPrimary } = colors;

    it("should keep the text on a filled button readable", () => {
      expect(color.contrast(textOnPrimary, primary.z)).toBeGreaterThanOrEqual(4.5);
    });

    it.each(["l0", "l1", "l2"] as const)(
      "should keep primary text readable on %s and on a tint over it",
      (step) => {
        const tint = color.over(primary.z, gray[step], 0.15);
        expect(color.contrast(primaryText, gray[step])).toBeGreaterThanOrEqual(4.5);
        expect(color.contrast(primaryText, tint)).toBeGreaterThanOrEqual(4.5);
      },
    );
  });

  describe("legible", () => {
    it("should lift a dark color to the band floor on the dark theme", () => {
      expect(lightness(theme.legible("#202060", DARK))).toBeCloseTo(DARK.symbol.lMin);
    });

    it("should cap a pale color at the band ceiling on the light theme", () => {
      expect(lightness(theme.legible("#F7AEF8", LIGHT))).toBeCloseTo(LIGHT.symbol.lMax);
    });

    it("should snap a gray to the extreme of the theme", () => {
      expect(lightness(theme.legible("#333333", DARK))).toBeCloseTo(1);
      expect(lightness(theme.legible("#CCCCCC", LIGHT))).toBeCloseTo(0);
    });

    it("should keep the alpha", () => {
      expect(color.opacity(theme.legible("#20206080", DARK))).toBeCloseTo(0.5, 2);
    });
  });

  describe("symbolColor", () => {
    it.each([
      ["light", LIGHT],
      ["dark", DARK],
    ])("should return the default gray with no color on the %s theme", (_, t) => {
      expect(theme.symbolColor(t)).toEqual(t.colors.gray.l10);
    });

    it("should return the color of the symbol as it reads on the theme", () => {
      expect(theme.symbolColor(DARK, "#202060")).toEqual(
        theme.legible("#202060", DARK),
      );
    });

    it("should keep a gray that a person picked apart from the default", () => {
      const picked = LIGHT.colors.gray.l10;
      expect(theme.symbolColor(LIGHT, picked)).toEqual(theme.legible(picked, LIGHT));
      expect(theme.symbolColor(LIGHT, picked)).not.toEqual(theme.symbolColor(LIGHT));
    });
  });

  describe("resolve", () => {
    const pair: theme.Pair = { light: "#DC136C", dark: "#20A4F3" };

    it("should return the light value on the light theme", () => {
      expect(theme.resolve(pair, LIGHT)).toEqual(color.construct("#DC136C"));
    });

    it("should return the dark value on the dark theme", () => {
      expect(theme.resolve(pair, DARK)).toEqual(color.construct("#20A4F3"));
    });

    it("should derive an absent dark value from the band", () => {
      expect(theme.resolve({ light: "#202060" }, DARK)).toEqual(
        theme.legible("#202060", DARK),
      );
    });

    it("should ignore the band on the light theme", () => {
      expect(theme.resolve({ light: "#F7AEF8" }, LIGHT)).toEqual(
        color.construct("#F7AEF8"),
      );
    });
  });

  describe("textOn", () => {
    const [NAVY, WHEAT] = ["#003366", "#f5deb3"];

    describe.each([
      ["light", LIGHT],
      ["dark", DARK],
    ])("on the %s theme", (_, t) => {
      const { l0, l9, l11 } = t.colors.gray;

      it("should keep the text with no fill, or a clear one", () => {
        expect(theme.textOn(t, l11)).toEqual(l11);
        expect(theme.textOn(t, l11, color.setOpacity(NAVY, 0))).toEqual(l11);
        expect(theme.mutedTextOn(t)).toEqual(l9);
        expect(theme.mutedTextOn(t, color.setOpacity(NAVY, 0))).toEqual(l9);
      });

      it("should take the side of the theme that reads best on a fill", () => {
        const [light, dark] = color.isLight(l0) ? [l0, l11] : [l11, l0];
        expect(theme.textOn(t, l11, NAVY)).toEqual(light);
        expect(theme.textOn(t, l11, WHEAT)).toEqual(dark);
      });

      it("should read a thin fill as the theme behind it", () => {
        expect(theme.textOn(t, l11, color.setOpacity(NAVY, 0.1))).toEqual(l11);
        expect(theme.textOn(t, l11, color.setOpacity(WHEAT, 0.1))).toEqual(l11);
      });

      it.each([NAVY, WHEAT])("should keep quiet text legible on %s", (fill) => {
        const muted = theme.mutedTextOn(t, fill);
        const text = theme.textOn(t, l11, fill);
        expect(color.contrast(muted, fill)).toBeGreaterThan(4.5);
        expect(color.contrast(muted, fill)).toBeLessThan(color.contrast(text, fill));
      });
    });
  });

  describe("fontString", () => {
    it("should name the face that Pluto registers for each Inter weight", () => {
      expect(theme.fontString(LIGHT, { level: "p", weight: 200 })).toContain(
        "Inter Two,",
      );
      expect(theme.fontString(LIGHT, { level: "p", weight: 300 })).toContain(
        "Inter Three,",
      );
    });
  });
});
