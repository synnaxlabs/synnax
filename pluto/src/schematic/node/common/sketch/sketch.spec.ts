// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Sketch } from "@/schematic/node/common/sketch";

const SQUARE: Sketch.Sketch = {
  shapes: '<path d="M0 0H10" />',
  x0: -4,
  x1: 16,
  y0: -5,
  y1: 5,
  handles: [
    ["1", "left", [-4, 0]],
    ["2", "top", [6, -5]],
  ],
};

describe("Sketch", () => {
  describe("rounded", () => {
    it("should draw square corners at a radius of zero", () => {
      expect(Sketch.rounded(0, 0, 4, 2, 0)).toBe("M-2 -1H2V1H-2Z");
    });

    it("should round each corner at a radius above zero", () => {
      expect(Sketch.rounded(0, 0, 4, 2, 0.5).match(/A0.5 0.5/g)).toHaveLength(4);
    });
  });

  describe("paint", () => {
    it("should fill every shape in one path and draw their lit edges in another", () => {
      const markup = Sketch.paint(
        Sketch.STEEL,
        Sketch.plate(0, 0, 10, 4),
        Sketch.plate(0, 10, 10, 4),
      );
      expect(markup.match(/<path/g)).toHaveLength(2);
      expect(markup).toContain(`fill="${Sketch.STEEL.fill}"`);
      expect(markup).toContain(`stroke="${Sketch.STEEL.lit}"`);
    });

    it("should draw no lit edges for steel with no lit color", () => {
      const back: Sketch.Steel = { fill: "black", edge: "gray" };
      expect(
        Sketch.paint(back, Sketch.plate(0, 0, 10, 4)).match(/<path/g),
      ).toHaveLength(1);
    });
  });

  describe("layout", () => {
    it("should size the drawing to the box of its sketch", () => {
      const { svg, width } = Sketch.layout(SQUARE);
      expect(svg).toContain('viewBox="0 0 20 10"');
      expect(svg).toContain('transform="translate(4 5)"');
      expect(width).toBe(20);
    });

    it("should place each handle as a share of the box", () => {
      expect(Sketch.layout(SQUARE).handles).toEqual([
        { key: "1", position: { x: 0, y: 0.5 }, orientation: "left" },
        { key: "2", position: { x: 0.5, y: 0 }, orientation: "top" },
      ]);
    });
  });

  describe("layoutOnLine", () => {
    it("should center the drawing on the point where its pipe meets it", () => {
      const { svg, width } = Sketch.layoutOnLine(SQUARE, [], 1);
      expect(svg).toContain('viewBox="0 0 34 12"');
      expect(svg).toContain('transform="translate(17 6)"');
      expect(width).toBe(34);
    });

    it("should place a handle on the middle of each side its ports name", () => {
      expect(
        Sketch.layoutOnLine(SQUARE, [
          ["1", "left"],
          ["2", "bottom"],
        ]).handles,
      ).toEqual([
        { key: "1", position: { x: 0, y: 0.5 }, orientation: "left" },
        { key: "2", position: { x: 0.5, y: 1 }, orientation: "bottom" },
      ]);
    });
  });

  describe("createBuiltin", () => {
    it("should draw a built-in at one pixel to each unit of its sketch", () => {
      const spec = Sketch.createBuiltin(Sketch.layout(SQUARE), {});
      expect(spec.scale).toBe(1);
      expect(spec.strokeScaled).toBe(false);
      expect(spec.handles).toEqual(Sketch.layout(SQUARE).handles);
    });
  });
});
