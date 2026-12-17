// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, test } from "vitest";

import { box } from "@/spatial/box";
import { location } from "@/spatial/location";
import type { xy } from "@/spatial/xy";

describe("Box", () => {
  describe("constants", () => {
    it("should freeze ZERO and DECIMAL", () => {
      expect(Object.isFrozen(box.ZERO)).toBe(true);
      expect(Object.isFrozen(box.DECIMAL)).toBe(true);
    });
  });
  describe("construction", () => {
    test("from dom rect", () => {
      const b = box.construct({ left: 0, top: 0, right: 10, bottom: 10 });
      expect(box.topLeft(b)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b)).toEqual({ x: 10, y: 0 });
      expect(box.bottomLeft(b)).toEqual({ x: 0, y: 10 });
      expect(box.bottomRight(b)).toEqual({ x: 10, y: 10 });
    });
    test("from two points", () => {
      const b = box.construct({ x: 0, y: 0 }, { x: 10, y: 10 });
      expect(box.topLeft(b)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b)).toEqual({ x: 10, y: 0 });
      expect(box.bottomLeft(b)).toEqual({ x: 0, y: 10 });
      expect(box.bottomRight(b)).toEqual({ x: 10, y: 10 });
    });
    test("from point and dimensions", () => {
      const b = box.construct({ x: 0, y: 0 }, { width: 10, height: 10 });
      expect(box.topLeft(b)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b)).toEqual({ x: 10, y: 0 });
      expect(box.bottomLeft(b)).toEqual({ x: 0, y: 10 });
      expect(box.bottomRight(b)).toEqual({ x: 10, y: 10 });
    });
    test("from point and width and height", () => {
      const b = box.construct({ x: 0, y: 0 }, 10, 10);
      expect(box.topLeft(b)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b)).toEqual({ x: 10, y: 0 });
      expect(box.bottomLeft(b)).toEqual({ x: 0, y: 10 });
      expect(box.bottomRight(b)).toEqual({ x: 10, y: 10 });
    });
    test("from raw params", () => {
      const b = box.construct(0, 0, 10, 10);
      expect(box.topLeft(b)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b)).toEqual({ x: 10, y: 0 });
      expect(box.bottomLeft(b)).toEqual({ x: 0, y: 10 });
      expect(box.bottomRight(b)).toEqual({ x: 10, y: 10 });
    });
    test("from first coordinate and raw params", () => {
      const b = box.construct({ x: 0, y: 0 }, 10, 10);
      expect(box.topLeft(b)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b)).toEqual({ x: 10, y: 0 });
      expect(box.bottomLeft(b)).toEqual({ x: 0, y: 10 });
      expect(box.bottomRight(b)).toEqual({ x: 10, y: 10 });
    });
    test("from first coordinate and raw params 2", () => {
      const b = box.construct({ x: 0, y: 0 }, undefined, 10, 10);
      expect(box.topLeft(b)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b)).toEqual({ x: 10, y: 0 });
      expect(box.bottomLeft(b)).toEqual({ x: 0, y: 10 });
      expect(box.bottomRight(b)).toEqual({ x: 10, y: 10 });
    });
    test("from a box, as a new box", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.construct(b);
      expect(b2).not.toBe(b);
      expect(box.equals(b2, b)).toBe(true);
    });
    test("from a box, with a new root", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.construct(b, undefined, 0, 0, location.BOTTOM_LEFT);
      expect(b2.root).toEqual(location.BOTTOM_LEFT);
      expect(b.root).toEqual(location.TOP_LEFT);
    });
  });
  describe("reading", () => {
    const rect = { left: 2, top: 3, right: 12, bottom: 23 };
    const FORMS: Array<[string, box.Crude]> = [
      ["box", box.construct(rect)],
      ["DOM rect", rect],
      ["element", { getBoundingClientRect: () => rect }],
    ];
    describe.each(FORMS)("from a %s", (_, b) => {
      it("should read its sides and size", () => {
        expect(box.left(b)).toBe(2);
        expect(box.top(b)).toBe(3);
        expect(box.right(b)).toBe(12);
        expect(box.bottom(b)).toBe(23);
        expect(box.width(b)).toBe(10);
        expect(box.height(b)).toBe(20);
        expect(box.signedWidth(b)).toBe(10);
        expect(box.signedHeight(b)).toBe(20);
      });
      it("should read its points and bounds", () => {
        expect(box.center(b)).toEqual({ x: 7, y: 13 });
        expect(box.topLeft(b)).toEqual({ x: 2, y: 3 });
        expect(box.bottomRight(b)).toEqual({ x: 12, y: 23 });
        expect(box.root(b)).toEqual({ x: 2, y: 3 });
        expect(box.xBounds(b)).toEqual({ lower: 2, upper: 12 });
        expect(box.yBounds(b)).toEqual({ lower: 3, upper: 23 });
        expect(box.contains(b, { x: 7, y: 13 })).toBe(true);
        expect(box.bound([b])).toEqual(box.construct(rect));
      });
    });
    it("should read a frozen box without changing it", () => {
      const b: box.Box = Object.freeze({
        one: Object.freeze({ x: 0, y: 0 }),
        two: Object.freeze({ x: 10, y: 20 }),
        root: location.TOP_LEFT,
      });
      const other = box.construct(5, 5, 10, 10);
      expect(box.dims(b)).toEqual({ width: 10, height: 20 });
      expect(box.css(b)).toEqual({ top: 0, left: 0, width: 10, height: 20 });
      expect(box.topRight(b)).toEqual({ x: 10, y: 0 });
      expect(box.bottomLeft(b)).toEqual({ x: 0, y: 20 });
      expect(box.edgePoints(b, "right")).toEqual([
        { x: 10, y: 0 },
        { x: 10, y: 20 },
      ]);
      expect(box.contains(b, other)).toBe(false);
      expect(box.intersection(b, other)).toEqual(box.construct(5, 5, 5, 10));
      expect(box.translate(b, { x: 1, y: 1 })).toEqual(box.construct(1, 1, 10, 20));
      expect(box.resize(b, { width: 4, height: 4 })).toEqual(box.construct(0, 0, 4, 4));
      expect(box.round(b)).toEqual(b);
      expect(box.truncate(b, 0)).toEqual(b);
      expect(box.positionInCenter(other, b)).toEqual(box.construct(0, 5, 10, 10));
      expect(b).toEqual(box.construct(0, 0, 10, 20));
    });
  });
  describe("zod schema", () => {
    const CASES: Array<[string, unknown]> = [
      [
        "raw string root",
        {
          root: { x: "left", y: "top" },
          one: { x: 0, y: 0 },
          two: { x: 10, y: 10 },
        },
      ],
      [
        "string instance root",
        {
          root: { x: String("left"), y: String("top") },
          one: { x: 0, y: 0 },
          two: { x: 10, y: 10 },
        },
      ],
    ];
    CASES.forEach(([title, value]) => {
      it(`should parse ${title}`, () => {
        expect(() => box.box.parse(value)).not.toThrow();
      });
    });
  });
  describe("properties", () => {
    const b = box.construct(20, 30, 40, 50);
    describe("loc", () => {
      const v: location.Outer[] = ["left", "right", "top", "bottom"];
      const expected: number[] = [20, 60, 30, 80];
      v.forEach((v, i) => {
        test(`loc-${v}`, () => expect(box.loc(b, v)).toEqual(expected[i]));
      });
    });
    describe("xyLoc", () => {
      const v: location.XY[] = [
        location.BOTTOM_CENTER,
        location.CENTER_LEFT,
        location.CENTER_RIGHT,
        location.TOP_CENTER,
        location.BOTTOM_LEFT,
        location.BOTTOM_RIGHT,
        location.TOP_LEFT,
        location.TOP_RIGHT,
      ];
      const expected: xy.Crude[] = [
        { x: 40, y: 80 },
        { x: 20, y: 55 },
        { x: 60, y: 55 },
        { x: 40, y: 30 },
        { x: 20, y: 80 },
        { x: 60, y: 80 },
        { x: 20, y: 30 },
        { x: 60, y: 30 },
      ];
      v.forEach((v, i) => {
        test(`xyLoc-${v.x}-${v.y}`, () => expect(box.xyLoc(b, v)).toEqual(expected[i]));
      });
    });
  });
  describe("center", () => {
    it("should return the center of a box", () => {
      expect(box.center(box.construct(20, 30, 40, 50))).toEqual({ x: 40, y: 55 });
    });
    it("should return the center of an inverted box", () => {
      const b = box.construct({ x: 10, y: 10 }, { x: 0, y: 0 });
      expect(box.center(b)).toEqual({ x: 5, y: 5 });
    });
    it("should return the center of a box with a bottom left root", () => {
      const b = box.construct(0, 0, 10, 10, location.BOTTOM_LEFT);
      expect(box.center(b)).toEqual({ x: 5, y: 5 });
    });
  });
  describe("equality", () => {
    it("should be equal to itself", () => {
      const b = box.construct(0, 0, 10, 10);
      expect(box.equals(b, b)).toBe(true);
    });
    it("should be equal to a box with the same values", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.construct(0, 0, 10, 10);
      expect(box.equals(b, b2)).toBe(true);
    });
  });
  describe("positionInCenterOf", () => {
    it("should position the box in the center of the other box", () => {
      let b = box.construct(0, 0, 10, 10);
      const b2 = box.construct(0, 0, 20, 20);
      b = box.positionInCenter(b, b2);
      expect(box.topLeft(b)).toEqual({ x: 5, y: 5 });
      expect(box.topRight(b)).toEqual({ x: 15, y: 5 });
      expect(box.bottomLeft(b)).toEqual({ x: 5, y: 15 });
      expect(box.bottomRight(b)).toEqual({ x: 15, y: 15 });
    });
  });
  describe("constructWithAlternateRoot", () => {
    it("should construct a box with the given root", () => {
      const b = box.constructWithAlternateRoot(
        10,
        10,
        10,
        10,
        location.BOTTOM_RIGHT,
        location.TOP_LEFT,
      );
      expect(box.topLeft(b)).toEqual({ x: 0, y: 0 });
      const b2 = box.constructWithAlternateRoot(
        10,
        10,
        10,
        10,
        location.TOP_LEFT,
        location.TOP_LEFT,
      );
      expect(box.topLeft(b2)).toEqual({ x: 10, y: 10 });
      const b3 = box.constructWithAlternateRoot(
        10,
        10,
        10,
        10,
        location.BOTTOM_LEFT,
        location.TOP_LEFT,
      );
      expect(box.topLeft(b3)).toEqual({ x: 10, y: 0 });
    });
  });
  describe("resize", () => {
    it("should resize the x dimension of the box", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.resize(b, "x", 20);
      expect(box.height(b2)).toBe(10);
      expect(box.width(b2)).toBe(20);
      expect(box.topLeft(b2)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b2)).toEqual({ x: 20, y: 0 });
      expect(box.bottomLeft(b2)).toEqual({ x: 0, y: 10 });
      expect(box.bottomRight(b2)).toEqual({ x: 20, y: 10 });
    });
    it("should resize the y dimension of the box", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.resize(b, "y", 20);
      expect(box.height(b2)).toBe(20);
      expect(box.width(b2)).toBe(10);
      expect(box.topLeft(b2)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b2)).toEqual({ x: 10, y: 0 });
      expect(box.bottomLeft(b2)).toEqual({ x: 0, y: 20 });
      expect(box.bottomRight(b2)).toEqual({ x: 10, y: 20 });
    });
    it("should resize both dimensions of the box", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.resize(b, { width: 20, height: 20 });
      expect(box.height(b2)).toBe(20);
      expect(box.width(b2)).toBe(20);
      expect(box.topLeft(b2)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b2)).toEqual({ x: 20, y: 0 });
      expect(box.bottomLeft(b2)).toEqual({ x: 0, y: 20 });
      expect(box.bottomRight(b2)).toEqual({ x: 20, y: 20 });
    });
  });
  describe("translate", () => {
    it("should translate the box by the given coordinate", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.translate(b, { x: 10, y: 10 });
      expect(box.topLeft(b2)).toEqual({ x: 10, y: 10 });
      expect(box.topRight(b2)).toEqual({ x: 20, y: 10 });
      expect(box.bottomLeft(b2)).toEqual({ x: 10, y: 20 });
      expect(box.bottomRight(b2)).toEqual({ x: 20, y: 20 });
    });
    it("should translate the box by the given x amount", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.translate(b, "x", 10);
      expect(box.topLeft(b2)).toEqual({ x: 10, y: 0 });
      expect(box.topRight(b2)).toEqual({ x: 20, y: 0 });
      expect(box.bottomLeft(b2)).toEqual({ x: 10, y: 10 });
      expect(box.bottomRight(b2)).toEqual({ x: 20, y: 10 });
    });
    it("should translate the box by the given y amount", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.translate(b, "y", 10);
      expect(box.topLeft(b2)).toEqual({ x: 0, y: 10 });
      expect(box.topRight(b2)).toEqual({ x: 10, y: 10 });
      expect(box.bottomLeft(b2)).toEqual({ x: 0, y: 20 });
      expect(box.bottomRight(b2)).toEqual({ x: 10, y: 20 });
    });
  });
  describe("truncate", () => {
    it("should truncte the precision of the coordinates", () => {
      const b = box.construct(
        { x: 0.123456, y: 0.123456 },
        { x: 10.123456, y: 10.123456 },
      );
      const b2 = box.truncate(b, 2);
      expect(box.topLeft(b2)).toEqual({ x: 0.12, y: 0.12 });
      expect(box.topRight(b2)).toEqual({ x: 10.12, y: 0.12 });
      expect(box.bottomLeft(b2)).toEqual({ x: 0.12, y: 10.12 });
      expect(box.bottomRight(b2)).toEqual({ x: 10.12, y: 10.12 });
    });
  });
  describe("intersection", () => {
    it("should return the intersection of two boxes", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.construct(5, 5, 15, 15);
      const b3 = box.intersection(b, b2);
      expect(box.topLeft(b3)).toEqual({ x: 5, y: 5 });
      expect(box.topRight(b3)).toEqual({ x: 10, y: 5 });
      expect(box.bottomLeft(b3)).toEqual({ x: 5, y: 10 });
      expect(box.bottomRight(b3)).toEqual({ x: 10, y: 10 });
    });
    it("should intersect boxes rooted in the bottom left", () => {
      expect(box.intersection(box.DECIMAL, box.DECIMAL)).toEqual(box.DECIMAL);
      const a = box.construct(0, 0, 10, 10, location.BOTTOM_LEFT);
      const b = box.construct(5, 5, 10, 10, location.BOTTOM_LEFT);
      expect(box.intersection(a, b)).toEqual(
        box.construct(5, 5, 5, 5, location.BOTTOM_LEFT),
      );
    });
    it("should intersect boxes rooted in the top right", () => {
      const a = box.construct(0, 0, 10, 10, location.TOP_RIGHT);
      const b = box.construct(5, 5, 10, 10, location.TOP_RIGHT);
      expect(box.intersection(a, b)).toEqual(
        box.construct(5, 5, 5, 5, location.TOP_RIGHT),
      );
    });
    it("should return a zero box if there is no intersection", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.construct(15, 15, 20, 20);
      const b3 = box.intersection(b, b2);
      expect(box.topLeft(b3)).toEqual({ x: 0, y: 0 });
      expect(box.topRight(b3)).toEqual({ x: 0, y: 0 });
      expect(box.bottomLeft(b3)).toEqual({ x: 0, y: 0 });
      expect(box.bottomRight(b3)).toEqual({ x: 0, y: 0 });
    });
  });
  describe("area", () => {
    it("should return the area of the box", () => {
      const b = box.construct(0, 0, 10, 10);
      expect(box.area(b)).toBe(100);
    });
  });
  describe("areaIsZero", () => {
    it("should return true if the area is zero", () => {
      const b = box.construct(0, 0, 0, 0);
      expect(box.areaIsZero(b)).toBe(true);
    });
    it("should return false if the area is not zero", () => {
      const b = box.construct(0, 0, 10, 10);
      expect(box.areaIsZero(b)).toBe(false);
    });
  });
  describe("yBounds", () => {
    it("should return the y bounds of the box", () => {
      const b = box.construct(0, 0, 10, 10);
      expect(box.yBounds(b)).toEqual({ lower: 0, upper: 10 });
    });
  });
  describe("xBounds", () => {
    it("should return the x bounds of the box", () => {
      const b = box.construct(0, 0, 10, 10);
      expect(box.xBounds(b)).toEqual({ lower: 0, upper: 10 });
    });
  });
  describe("contains", () => {
    it("should contain a point in a box rooted in the bottom left", () => {
      expect(box.contains(box.DECIMAL, { x: 0.5, y: 0.5 })).toBe(true);
      expect(box.contains(box.DECIMAL, { x: 0.5, y: 1.5 })).toBe(false);
    });
    it("should contain a point in a box rooted in the top right", () => {
      const b = box.construct(0, 0, 10, 10, location.TOP_RIGHT);
      expect(box.contains(b, { x: 5, y: 5 })).toBe(true);
      expect(box.contains(b, { x: 15, y: 5 })).toBe(false);
    });
    it("should contain a box in a box rooted in the bottom left", () => {
      const b = box.construct(0, 0, 10, 10, location.BOTTOM_LEFT);
      const inner = box.construct(2, 2, 5, 5, location.BOTTOM_LEFT);
      expect(box.contains(b, inner)).toBe(true);
      expect(box.contains(inner, b)).toBe(false);
    });
    describe("inclusive of border", () => {
      it("should return true if the box completely contains the other box", () => {
        const b = box.construct(0, 0, 20, 20);
        const b2 = box.construct(5, 5, 15, 15);
        expect(box.contains(b, b2)).toBe(true);
      });
      it("should return true if the box completely contains the other box", () => {
        const b = box.construct(0, 0, 20, 20);
        const b2 = box.construct(5, 5, 14, 14);
        expect(box.contains(b, b2)).toBe(true);
      });
      it("should return false if the box does not completely contain the other box", () => {
        const b = box.construct(0, 0, 10, 10);
        const b2 = box.construct(5, 5, 15, 15);
        expect(box.contains(b, b2)).toBe(false);
      });
      it("should return true if the two boxes are equal", () => {
        const b = box.construct(0, 0, 10, 10);
        expect(box.contains(b, b)).toBe(true);
      });
      it("should return true if the box contains the point", () => {
        const b = box.construct(0, 0, 10, 10);
        const p = { x: 5, y: 5 };
        expect(box.contains(b, p)).toBe(true);
      });
      it("should return false if the box does not contain the point", () => {
        const b = box.construct(0, 0, 10, 10);
        const p = { x: 15, y: 15 };
        expect(box.contains(b, p)).toBe(false);
      });
      it("should return true if the point is on the border", () => {
        const b = box.construct(0, 0, 10, 10);
        const p = { x: 10, y: 10 };
        expect(box.contains(b, p)).toBe(true);
      });
    });
    describe("exclusive of border", () => {
      it("should return false if the box completely contains the other box", () => {
        const b = box.construct(0, 0, 20, 20);
        const b2 = box.construct(5, 5, 15, 15);
        expect(box.contains(b, b2, false)).toBe(false);
      });
      it("should return true if the box completely contains the other box", () => {
        const b = box.construct(0, 0, 20, 20);
        const b2 = box.construct(5, 5, 14, 14);
        expect(box.contains(b, b2, false)).toBe(true);
      });
      it("should return false if the box does not completely contain the other box", () => {
        const b = box.construct(0, 0, 10, 10);
        const b2 = box.construct(5, 5, 15, 15);
        expect(box.contains(b, b2, false)).toBe(false);
      });
      it("should return false if the two boxes are equal", () => {
        const b = box.construct(0, 0, 10, 10);
        expect(box.contains(b, b, false)).toBe(false);
      });
      it("should return false if the box contains the point", () => {
        const b = box.construct(0, 0, 10, 10);
        const p = { x: 5, y: 5 };
        expect(box.contains(b, p, false)).toBe(true);
      });
      it("should return false if the box does not contain the point", () => {
        const b = box.construct(0, 0, 10, 10);
        const p = { x: 15, y: 15 };
        expect(box.contains(b, p, false)).toBe(false);
      });
      it("should return false if the point is on the border", () => {
        const b = box.construct(0, 0, 10, 10);
        const p = { x: 10, y: 10 };
        expect(box.contains(b, p, false)).toBe(false);
      });
    });
  });
  describe("css", () => {
    it("should return the box as an object of css properties", () => {
      const b = box.construct(0, 0, 10, 10);
      expect(box.css(b)).toEqual({
        left: 0,
        top: 0,
        width: 10,
        height: 10,
      });
    });
  });
  describe("copy", () => {
    it("should return a copy of the box", () => {
      const b = box.construct(0, 0, 10, 10);
      const b2 = box.copy(b);
      expect(box.equals(b, b2)).toBe(true);
    });
  });
  describe("edgePoints", () => {
    interface Spec {
      box: box.Box;
      loc: location.Outer;
      expected: [xy.XY, xy.XY];
    }

    const SPECS: Spec[] = [
      {
        box: box.construct(0, 0, 10, 10),
        loc: "top",
        expected: [
          { x: 0, y: 0 },
          { x: 10, y: 0 },
        ],
      },
      {
        box: box.construct(0, 0, 10, 10),
        loc: "bottom",
        expected: [
          { x: 0, y: 10 },
          { x: 10, y: 10 },
        ],
      },
      {
        box: box.construct(0, 0, 10, 10),
        loc: "left",
        expected: [
          { x: 0, y: 0 },
          { x: 0, y: 10 },
        ],
      },
      {
        box: box.construct(0, 0, 10, 10),
        loc: "right",
        expected: [
          { x: 10, y: 0 },
          { x: 10, y: 10 },
        ],
      },
    ];
    SPECS.forEach(({ box: b, loc, expected }) => {
      test(`edgePoints-${loc}`, () => {
        expect(box.edgePoints(b, loc)).toEqual(expected);
      });
    });
  });
  describe("bound", () => {
    it("should return the smallest box around the given boxes", () => {
      const b = box.bound([
        box.construct({ x: 10, y: 20 }, { width: 5, height: 5 }),
        box.construct({ x: 0, y: 30 }, { width: 2, height: 10 }),
      ]);
      expect(b).toEqual(box.construct({ x: 0, y: 20 }, { x: 15, y: 40 }));
    });
    it("should bound DOM rects", () => {
      const b = box.bound([
        { left: 1, top: 2, right: 3, bottom: 4 },
        { left: -1, top: 3, right: 2, bottom: 9 },
      ]);
      expect(b).toEqual(box.construct({ x: -1, y: 2 }, { x: 3, y: 9 }));
    });
    it("should bound points", () => {
      const b = box.bound([
        { x: 3, y: -2 },
        { x: -4, y: 7 },
        { x: 1, y: 1 },
      ]);
      expect(b.one).toEqual({ x: -4, y: -2 });
      expect(b.two).toEqual({ x: 3, y: 7 });
      expect(b.root).toEqual(location.TOP_LEFT);
    });
    it("should bound a mix of boxes and points", () => {
      const b = box.bound([box.construct(0, 0, 2, 2), { x: 5, y: -1 }]);
      expect(b).toEqual(box.construct({ x: 0, y: -1 }, { x: 5, y: 2 }));
    });
    it("should throw when given nothing to bound", () => {
      expect(() => box.bound([])).toThrow("cannot bound zero boxes or points");
    });
  });

  describe("crude inputs", () => {
    const rect = { left: 0, top: 0, right: 10, bottom: 20 };
    const el = { getBoundingClientRect: () => rect as DOMRect };
    const b = box.construct(rect);
    it("should copy a crude box", () => expect(box.copy(el)).toEqual(b));
    it("should compare crude boxes", () =>
      expect(box.equals(el, rect as DOMRect)).toBe(true));
    it("should take the dimensions of a crude box", () => {
      expect(box.dims(el)).toEqual({ width: 10, height: 20 });
      expect(box.signedDims(el)).toEqual({ signedWidth: 10, signedHeight: 20 });
    });
    it("should take the css of a crude box", () =>
      expect(box.css(el)).toEqual({ top: 0, left: 0, width: 10, height: 20 }));
    it("should take the area and aspect of a crude box", () => {
      expect(box.area(el)).toBe(200);
      expect(box.areaIsZero(el)).toBe(false);
      expect(box.aspect(el)).toBe(0.5);
    });
    it("should re-root a crude box", () =>
      expect(box.reRoot(el, location.BOTTOM_LEFT).root).toEqual(location.BOTTOM_LEFT));
    it("should intersect crude boxes", () =>
      expect(
        box.intersection(el, { left: 5, top: 5, right: 15, bottom: 15 } as DOMRect),
      ).toEqual(box.construct({ x: 5, y: 5 }, { x: 10, y: 15 })));
  });
});
