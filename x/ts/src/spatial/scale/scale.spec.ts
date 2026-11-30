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
import { scale } from "@/spatial/scale";

type ScaleSpec = [name: string, scale: scale.Transform<number>, i: number, o: number];

describe("Transform", () => {
  const simpleScale = scale.Transform.scale<number>(0, 10).scale(0, 1);
  const translateScale = scale.Transform.scale<number>(0, 10).translate(5).scale(0, 1);
  const translateMagnifyScale = scale.Transform.scale<number>(0, 10)
    .translate(5)
    .magnify(2)
    .scale(0, 1);
  describe("position", () => {
    const positionSpecs: ScaleSpec[] = [
      ["basic", simpleScale, 0, 0],
      ["basic II", simpleScale, 5, 0.5],
      ["reverse basic", simpleScale.reverse(), 0, 0],
      ["reverse basic II", simpleScale.reverse(), 0.5, 5],
      ["translate", translateScale, 0, 0.5],
      ["translate II", translateScale, 5, 1],
      ["reverse translate", translateScale.reverse(), 0.5, 0],
      ["reverse translate II", translateScale.reverse(), 0, -5],
      ["translate magnify", translateMagnifyScale, 0, 1],
      ["translate magnify II", translateMagnifyScale, 5, 2],
      ["reverse translate magnify", translateMagnifyScale.reverse(), 1, 0],
      ["reverse translate magnify II", translateMagnifyScale.reverse(), 0, -5],
    ];
    positionSpecs.forEach(([name, scale, i, o]) => {
      it(`should return ${o} for ${i} on ${name}`, () => {
        expect(scale.pos(i)).toBe(o);
      });
    });
  });
  it("should sort a reversed pair of bounds it scales from", () => {
    const reversed = scale.Transform.scale<number>(10, 0).scale(0, 1);
    expect(reversed.pos(0)).toBe(0);
    expect(reversed.pos(10)).toBe(1);
    expect(
      scale.Transform.scale<number>({ lower: 10, upper: 0 }).scale(0, 1).pos(10),
    ).toBe(1);
  });
  describe("dimension", () => {
    const dimensionSpecs: ScaleSpec[] = [
      ["basic", simpleScale, 0, 0],
      ["basic II", simpleScale, 5, 0.5],
      ["reverse basic", simpleScale.reverse(), 0, 0],
      ["reverse basic II", simpleScale.reverse(), 0.5, 5],
      ["translate", translateScale, 0, 0],
      ["translate II", translateScale, 5, 0.5],
      ["reverse translate", translateScale.reverse(), 0.5, 5],
      ["translate magnify", translateMagnifyScale, 0, 0],
      ["translate magnify II", translateMagnifyScale, 5, 1],
    ];
    dimensionSpecs.forEach(([name, scale, i, o]) => {
      it(`should return ${o} for ${i} on ${name}`, () => expect(scale.dim(i)).toBe(o));
    });
  });
  describe("XYScale", () => {
    test("converting a DOM rect to decimal coordinates", () => {
      const s = scale.XY.scale(box.construct(100, 100, 1000, 1000)).scale(box.DECIMAL);
      const b1 = s.box(box.construct(100, 100, 1000, 1000));
      expect(box.bottomLeft(b1)).toEqual({ x: 0, y: 0 });
      const b2 = s.box(box.construct(200, 200, 200, 200));
      expect(box.bottomLeft(b2).x).toBeCloseTo(0.1);
      expect(box.bottomLeft(b2).y).toBeCloseTo(0.7);
    });
    it("should keep the root of a box through a dimensions scale", () => {
      const s = scale.XY.scale(box.construct(0, 0, 10, 10, location.BOTTOM_LEFT)).scale(
        {
          width: 1,
          height: 1,
        },
      );
      expect(s.box(box.construct(0, 0, 10, 10)).root).toEqual(location.BOTTOM_LEFT);
    });
  });
  describe("IDENTITY", () => {
    it("should stay the identity after a scale derives from it", () => {
      scale.Transform.IDENTITY.translate(5).magnify(2).reverse();
      expect(scale.Transform.IDENTITY.pos(3)).toBe(3);
    });
    it("should stay the identity after an XY scale derives from it", () => {
      scale.XY.IDENTITY.translate({ x: 5, y: 5 }).scale(box.construct(0, 0, 10, 10));
      expect(scale.XY.IDENTITY.pos({ x: 3, y: 4 })).toEqual({ x: 3, y: 4 });
    });
  });
  describe("transform", () => {
    it("should return the correct transform", () => {
      const s = scale.Transform.scale<number>(0, 10)
        .translate(5)
        .magnify(2)
        .scale(0, 1);
      const t = s.transform;
      expect(t.scale).toBe(0.2);
      expect(t.offset).toBe(1);
    });
    it("should return the correct transform for an XY scale", () => {
      const s = scale.XY.translate({ x: 5, y: 5 }).magnify({ x: 2, y: 2 });
      const t = s.transform;
      expect(t.scale).toEqual({ x: 2, y: 2 });
      expect(t.offset).toEqual({ x: 10, y: 10 });
    });
  });
  describe("fromScale", () => {
    it("should apply a linear scale", () => {
      const t = scale.Transform.fromScale({ type: "linear", slope: 2, offset: 3 });
      expect(t.pos(5)).toBe(13);
      expect(t.reverse().pos(13)).toBe(5);
    });
    it("should apply a map scale", () => {
      const t = scale.Transform.fromScale({
        type: "map",
        preScaled: { lower: 4, upper: 20 },
        scaled: { lower: 0, upper: 100 },
      });
      expect(t.pos(4)).toBe(0);
      expect(t.pos(12)).toBe(50);
      expect(t.pos(20)).toBe(100);
      expect(t.reverse().pos(50)).toBe(12);
    });
    it("should apply a map scale with an inverted scaled range", () => {
      const t = scale.Transform.fromScale({
        type: "map",
        preScaled: { lower: 4, upper: 20 },
        scaled: { lower: 100, upper: 0 },
      });
      expect(t.pos(4)).toBe(100);
      expect(t.pos(12)).toBe(50);
      expect(t.pos(20)).toBe(0);
    });
    it("should apply the identity for a parsed default map scale", () => {
      const s = scale.scaleZ.parse({ type: "map" });
      if (s.type !== "map") throw new Error("expected a map scale");
      expect(scale.Transform.fromScale(s).pos(0.25)).toBe(0.25);
    });
  });
  describe("scaleZ", () => {
    it("should reject a map scale with an empty raw range", () => {
      const result = scale.scaleZ.safeParse({
        type: "map",
        preScaled: { lower: 1, upper: 1 },
        scaled: { lower: 0, upper: 1 },
      });
      expect(result.success).toBe(false);
    });
    it("should reject a table whose raw values do not increase", () => {
      const result = scale.scaleZ.safeParse({
        type: "table",
        breakpoints: [
          { preScaled: 1, scaled: 0 },
          { preScaled: 1, scaled: 1 },
        ],
      });
      expect(result.success).toBe(false);
    });
    it("should reject a polynomial with no coefficients", () => {
      expect(scale.scaleZ.safeParse({ type: "polynomial", coeffs: [] }).success).toBe(
        false,
      );
    });
    it("should accept a map scale with an inverted scaled range", () => {
      const result = scale.scaleZ.safeParse({
        type: "map",
        preScaled: { lower: 0, upper: 1 },
        scaled: { lower: 1, upper: 0 },
      });
      expect(result.success).toBe(true);
    });
  });
});
