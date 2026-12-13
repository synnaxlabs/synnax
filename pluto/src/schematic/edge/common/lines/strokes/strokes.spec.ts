// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Strokes } from "@/schematic/edge/common/lines/strokes";

const ELL = [
  { x: 0, y: 0 },
  { x: 100, y: 0 },
  { x: 100, y: 60 },
];

describe("Strokes.parts", () => {
  it("should end each straight run where its corner starts", () => {
    const [a, b] = Strokes.parts(ELL, 10);
    expect(a).toMatchObject({
      from: { x: 0, y: 0 },
      to: { x: 90, y: 0 },
      length: 90,
      angle: 0,
      vertex: { x: 100, y: 0 },
      first: true,
      last: false,
    });
    expect(b).toMatchObject({
      from: { x: 100, y: 10 },
      to: { x: 100, y: 60 },
      length: 50,
      angle: 90,
      first: false,
      last: true,
    });
  });

  it("should shrink a corner to half of a short run", () => {
    const [a] = Strokes.parts(
      [
        { x: 0, y: 0 },
        { x: 8, y: 0 },
        { x: 8, y: 50 },
      ],
      10,
    );
    expect(a.length).toBe(4);
  });

  it("should give a run and its reverse the same angle", () => {
    const [left] = Strokes.parts(
      [
        { x: 100, y: 0 },
        { x: 0, y: 0 },
      ],
      10,
    );
    const [up] = Strokes.parts(
      [
        { x: 0, y: 100 },
        { x: 0, y: 0 },
      ],
      10,
    );
    expect(left.angle).toBe(0);
    expect(up.angle).toBe(90);
  });

  it("should skip a run of no length", () => {
    expect(
      Strokes.parts(
        [
          { x: 0, y: 0 },
          { x: 0, y: 0 },
          { x: 50, y: 0 },
        ],
        10,
      ),
    ).toHaveLength(1);
  });
});

describe("Strokes.corners", () => {
  it("should draw each corner as a curve through its point", () => {
    expect(Strokes.corners(ELL, 10)).toBe("M90,0Q100,0 100,10");
  });

  it("should draw nothing for a straight line", () => {
    expect(Strokes.corners(ELL.slice(0, 2), 10)).toBe("");
  });
});

describe("Strokes.fit", () => {
  it("should keep a pattern that already fits", () => {
    expect(Strokes.fit(60, 10, 5)).toEqual({ dash: 10, gap: 5, offset: 5 });
  });

  it("should stretch a pattern to a whole number of periods", () => {
    const f = Strokes.fit(70, 10, 5)!;
    expect(5 * (f.dash + f.gap)).toBeCloseTo(70);
    expect(f.dash / f.gap).toBeCloseTo(2);
    expect(f.offset).toBeCloseTo(f.dash / 2);
  });

  it("should draw solid a part too short for one period", () => {
    expect(Strokes.fit(7, 10, 5)).toBeNull();
  });
});

describe("Strokes.free", () => {
  it("should return the spans between the rests", () => {
    expect(
      Strokes.free(100, [
        [-Infinity, 10],
        [40, 50],
        [45, 60],
        [90, Infinity],
      ]),
    ).toEqual([
      [10, 40],
      [60, 90],
    ]);
  });

  it("should return the whole part when nothing rests on it", () => {
    expect(Strokes.free(80, [])).toEqual([[0, 80]]);
  });
});

describe("Strokes.spread", () => {
  it("should center glyphs in equal steps near the step asked for", () => {
    expect(Strokes.spread([0, 120], 10, 40)).toEqual([20, 60, 100]);
  });

  it("should fit a span with fewer glyphs when they would crowd", () => {
    expect(Strokes.spread([0, 30], 20, 10)).toEqual([15]);
  });

  it("should place nothing in a span too short for a glyph", () => {
    expect(Strokes.spread([0, 12], 10, 40)).toEqual([]);
  });
});

describe("Strokes.ribs", () => {
  it("should space ribs across each run, clear of the line's ends", () => {
    const d = Strokes.ribs(
      [
        { x: 0, y: 0 },
        { x: 40, y: 0 },
      ],
      10,
      3,
      4,
      [8, 8],
    );
    const xs = [...d.matchAll(/M([\d.]+),-3L/g)].map((m) => Number(m[1]));
    expect(xs).toEqual([10, 14, 18, 22, 26, 30]);
  });

  it("should keep each end clear by its own length", () => {
    const d = Strokes.ribs(
      [
        { x: 0, y: 0 },
        { x: 40, y: 0 },
      ],
      10,
      3,
      4,
      [8, 20],
    );
    const xs = [...d.matchAll(/M([\d.]+),-3L/g)].map((m) => Number(m[1]));
    expect(xs).toEqual([10, 14, 18]);
  });
});
