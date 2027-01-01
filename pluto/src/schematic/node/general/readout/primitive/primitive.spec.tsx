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
import { color, type text } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Primitive } from "@/schematic/node/general/readout/primitive";

const getUnits = (container: HTMLElement): HTMLElement => {
  const el = container.querySelector<HTMLElement>(".pluto-readout__units .lyra-text");
  if (el == null) throw new Error("expected a units text");
  return el;
};

const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);

const heightOf = (size: number): number => {
  const { container, unmount } = render(<Primitive.Box look={{ size, weight: 400 }} />);
  const box = container.querySelector<HTMLElement>(".pluto-readout");
  if (box == null) throw new Error("expected a box");
  const height = parseFloat(box.style.height);
  unmount();
  return height;
};

describe("Readout primitive", () => {
  describe("height", () => {
    it.each<[text.Level, Component.Size]>([
      ["small", "tiny"],
      ["h5", "small"],
      ["h4", "medium"],
      ["h3", "large"],
      ["h2", "huge"],
    ])("should give a number at %s the height of a %s control", (level, size) =>
      expect(heightOf(theme.fontSize(THEME, level))).toBe(Component.HEIGHTS[size]),
    );

    it.each([
      [13, 23],
      [18, 31],
      [24, 42],
    ])("should give a number of %i px a box between two controls", (size, height) =>
      expect(heightOf(size)).toBe(height),
    );

    it.each([
      ["below the smallest control", 8, 14],
      ["above the largest control", 54, 96],
    ])("should keep the ratio of the nearest control %s", (_, size, height) =>
      expect(heightOf(size)).toBe(height),
    );

    it("should never shrink the box of a larger number", () => {
      const heights = Array.from({ length: 113 }, (_, i) => heightOf(8 + i));
      expect(heights).toEqual([...heights].sort((a, b) => a - b));
    });
  });

  describe("units", () => {
    it("should paint the units in the quiet gray shade", () => {
      const { container } = render(
        <Primitive.Readout
          strokeColor={color.construct("#00ff00")}
          units="psi"
          orientation="left"
          look={{ size: 16, weight: 500 }}
          width={80}
        />,
      );
      const units = getUnits(container);
      expect(units.classList.contains("lyra--color-9")).toBe(true);
      expect(units.style.color).toBe("");
    });

    it("should hide the units cell when the units are empty", () => {
      const { container } = render(
        <Primitive.Readout
          strokeColor={color.construct("#00ff00")}
          units=""
          orientation="left"
          look={{ size: 16, weight: 500 }}
          width={80}
        />,
      );
      expect(container.querySelector(".pluto-readout__units")).toBeNull();
    });
  });
});
