// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { rect } from "@/schematic/rect";

const at = (left: number, top: number, width: number, height: number): rect.Rect =>
  rect.construct(box.construct({ x: left, y: top }, { width, height }));

describe("rect", () => {
  it("should grow the edges of a box by a margin", () => {
    const b = box.construct({ x: 10, y: 20 }, { width: 30, height: 40 });
    expect(rect.construct(b, 5)).toEqual({ left: 5, right: 45, top: 15, bottom: 65 });
  });

  it("should give each part of a line its width", () => {
    const points = [
      { x: 0, y: 0 },
      { x: 100, y: 0 },
      { x: 100, y: -50 },
    ];
    expect(rect.ofLine(points, 10)).toEqual([
      { left: -5, right: 105, top: -5, bottom: 5 },
      { left: 95, right: 105, top: -55, bottom: 5 },
    ]);
  });

  it("should bound the points of a path, or a stretch of them", () => {
    const points = [
      { x: 0, y: 0 },
      { x: 100, y: 0 },
      { x: 100, y: -50 },
    ];
    expect(rect.bounds(points, 5)).toEqual({
      left: -5,
      right: 105,
      top: -55,
      bottom: 5,
    });
    expect(rect.bounds(points, 0, 1, 3)).toEqual({
      left: 100,
      right: 100,
      top: -50,
      bottom: 0,
    });
  });

  it("should overlap only a rect whose inside meets it", () => {
    expect(rect.overlaps(at(0, 0, 10, 10), at(9, 9, 10, 10))).toBe(true);
    expect(rect.overlaps(at(0, 0, 10, 10), at(10, 0, 10, 10))).toBe(false);
    expect(rect.overlaps(at(0, 0, 10, 10), at(0, 20, 10, 10))).toBe(false);
  });

  describe("Cells", () => {
    it("should count the part of each rect inside the area", () => {
      const cells = new rect.Cells([at(0, 0, 10, 10), at(15, 0, 10, 10)]);
      expect(cells.covered(at(5, 0, 15, 10))).toBe(100);
    });

    it("should count a rect that spans many cells once", () => {
      const cells = new rect.Cells([at(-500, -500, 1000, 1000)]);
      expect(cells.covered(at(-200, -200, 400, 400))).toBe(160_000);
    });

    it("should count nothing for a rect that only touches the area", () => {
      const cells = new rect.Cells([at(0, 0, 10, 10)]);
      expect(cells.covered(at(10, 0, 10, 10))).toBe(0);
    });

    it("should read a rect that comes later", () => {
      const cells = new rect.Cells();
      expect(cells.covered(at(0, 0, 10, 10))).toBe(0);
      cells.add(at(5, 5, 10, 10));
      expect(cells.covered(at(0, 0, 10, 10))).toBe(25);
    });

    it("should leave out a rect that the caller skips", () => {
      const own = at(0, 0, 10, 10);
      const cells = new rect.Cells([own, at(5, 0, 5, 10)]);
      expect(cells.covered(at(0, 0, 10, 10), Infinity, (r) => r === own)).toBe(50);
    });

    it("should stop once the sum passes the limit", () => {
      const cells = new rect.Cells([at(0, 0, 10, 10), at(0, 0, 10, 10)]);
      expect(cells.covered(at(0, 0, 10, 10), 50)).toBe(100);
    });
  });
});
