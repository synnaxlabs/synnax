// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@synnaxlabs/lyra/component";
import { theme } from "@synnaxlabs/lyra/theme";
import { text } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { value } from "@/vis/value/aether";

const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);

const sizeOf = (level: text.Level): number => theme.fontSize(THEME, level);

describe("sizes", () => {
  describe("boxHeight", () => {
    it.each<[text.Level, Component.Size]>([
      ["small", "tiny"],
      ["h5", "small"],
      ["h4", "medium"],
      ["h3", "large"],
      ["h2", "huge"],
    ])("should give a number at %s the height of a %s control", (level, size) =>
      expect(value.boxHeight(sizeOf(level))).toBe(Component.HEIGHTS[size]),
    );

    it.each([
      [13, 23],
      [18, 31],
      [24, 42],
    ])("should give a number of %i px a box between two controls", (size, height) =>
      expect(value.boxHeight(size)).toBe(height),
    );

    it.each([
      ["below the smallest control", 8, 14],
      ["above the largest control", 54, 96],
    ])("should keep the ratio of the nearest control %s", (_, size, height) =>
      expect(value.boxHeight(size)).toBe(height),
    );

    it("should never shrink the box of a larger number", () => {
      for (let size = 9; size <= 120; size++)
        expect(value.boxHeight(size)).toBeGreaterThanOrEqual(value.boxHeight(size - 1));
    });
  });

  describe("unitsLook", () => {
    it.each<text.Level>(["h1", "h2", "h3", "h4", "h5", "small"])(
      "should draw the units of a number at %s one level down",
      (level) =>
        expect(value.unitsLook(sizeOf(level))).toEqual({
          size: sizeOf(text.downLevel(level)),
          weight: 400,
        }),
    );

    it("should draw the units smaller than the number at every size", () => {
      for (let size = 8; size <= 120; size++)
        expect(value.unitsLook(size).size).toBeLessThan(size);
    });
  });
});
