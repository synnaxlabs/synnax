// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Part } from "@/schematic/node/common/part";
import { GroupBox } from "@/schematic/node/groupBox";

/** lit returns where the lit edge of a steel part runs: its x, and its two ends. */
const lit = ({ d }: GroupBox.MarkShape): [x: number, y0: number, y1: number] => {
  const m = /^M(-?[\d.]+) (-?[\d.]+)V(-?[\d.]+)$/.exec(d);
  if (m == null) throw new Error(`${d} is not a lit edge`);
  return [Number(m[1]), Number(m[2]), Number(m[3])];
};

/** across returns how far the stub of a feedthrough spans across its line. */
const across = ({ d }: GroupBox.MarkShape): number => {
  const m = /^M-?[\d.]+ (-?[\d.]+)H-?[\d.]+V(-?[\d.]+)H/.exec(d);
  if (m == null) throw new Error(`${d} is not a stub`);
  return Number(m[2]) - Number(m[1]);
};

describe("GroupBox marks", () => {
  describe("markOf", () => {
    it("should mark a sealed wall with a port, or a feedthrough for a wire", () => {
      expect(GroupBox.markOf("sealed", false)).toBe("port");
      expect(GroupBox.markOf("sealed", true)).toBe("feedthrough");
    });

    it("should mark an enclosure with a port, or a gland for a wire", () => {
      expect(GroupBox.markOf("enclosure", false)).toBe("port");
      expect(GroupBox.markOf("enclosure", true)).toBe("gland");
    });

    it.each(["shield", "scope"] as const)("should not mark a %s", (kind) => {
      expect(GroupBox.markOf(kind, false)).toBeNull();
      expect(GroupBox.markOf(kind, true)).toBeNull();
      expect(GroupBox.marks(kind)).toBe(false);
    });
  });

  describe("drawMark", () => {
    it("should seat a port's flange pair on the outside face of the wall", () => {
      const [rings, seam] = GroupBox.drawMark("port", {
        half: 5,
        depth: 1.8,
        pins: [0],
      });
      const flange = Part.flange(1.8, 5);
      expect(rings.d).toBe(flange.rings.join(""));
      expect(seam.d).toBe(flange.seam);
    });

    it("should stand a feedthrough's stub on a plate, and through a thin wall", () => {
      const [onPlate] = GroupBox.drawMark("feedthrough", {
        half: 1,
        depth: 5,
        pins: [0],
      });
      const [onWall] = GroupBox.drawMark("feedthrough", {
        half: 1,
        depth: 0.75,
        pins: [0],
      });
      expect(onPlate.d.startsWith("M5 ")).toBe(true);
      expect(onWall.d.startsWith("M-0.75 ")).toBe(true);
    });

    it("should widen a feedthrough to hold each wire that shares it", () => {
      const span = (pins: number[]): number =>
        across(GroupBox.drawMark("feedthrough", { half: 1, depth: 1, pins })[0]);
      expect(span([0])).toBeCloseTo(10.5);
      expect(span([-15, -7.5, 0])).toBeCloseTo(23.5);
    });

    it("should center a shared gland on its pins", () => {
      const [, nut] = GroupBox.drawMark("gland", {
        half: 1,
        depth: 2.5,
        pins: [-10, 0],
      });
      const [, y0, y1] = lit(nut);
      expect((y0 + y1) / 2).toBeCloseTo(-5);
    });

    it("should draw a gland's lock nut inside the wall and its body outside", () => {
      const shapes = GroupBox.drawMark("gland", { half: 1, depth: 2.5, pins: [0] });
      expect(lit(shapes[1])[0]).toBeCloseTo(-2.5 - 2.6 + 0.6);
      expect(lit(shapes[4])[0]).toBeCloseTo(2.5 + 0.6);
    });
  });

  describe("reachOf", () => {
    it.each([
      ["port", 1.8, [1.8, 9.3]],
      ["feedthrough", 0.75, [-1.25, 25]],
      ["feedthrough", 5, [5, 23.25]],
      ["gland", 2.5, [-5.1, 14.5]],
    ] as const)("should reach a %s at depth %s from %s", (mark, depth, reach) => {
      const [lo, hi] = GroupBox.reachOf(mark, depth);
      expect(lo).toBeCloseTo(reach[0]);
      expect(hi).toBeCloseTo(reach[1]);
    });
  });
});
