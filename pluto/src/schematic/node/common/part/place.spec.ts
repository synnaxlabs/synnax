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

import { Part } from "@/schematic/node/common/part";

const STILL: Part.Frame = {
  origin: { x: 0, y: 0 },
  along: { x: 1, y: 0 },
  across: { x: 0, y: 1 },
};

const at = (x: number, y: number): Part.Frame => ({ ...STILL, origin: { x, y } });

const piece = (paint: string, frame: Part.Frame): Part.Piece<string> => ({
  paint,
  ...Part.place("M0 0H2V2H0Z", frame),
});

describe("Part.place", () => {
  it("should move path data to the frame's origin", () => {
    expect(Part.place("M0 0L1 2Z", at(10, 20)).d).toBe("M10 20L11 22Z");
  });

  it("should draw H and V as lines along the frame's axes", () => {
    const up: Part.Frame = {
      origin: { x: 5, y: 5 },
      along: { x: 0, y: -1 },
      across: { x: 1, y: 0 },
    };
    expect(Part.place("M0 0H2V3", up).d).toBe("M5 5L5 3L8 3");
  });

  it("should scale the radius of an arc with the frame", () => {
    const half: Part.Frame = {
      ...STILL,
      along: { x: 0.5, y: 0 },
      across: { x: 0, y: 0.5 },
    };
    expect(Part.place("M0 0A2 2 0 0 1 4 0", half).d).toBe("M0 0A1 1 0 0 1 2 0");
  });

  it("should turn an arc the other way in a frame that mirrors", () => {
    const mirror: Part.Frame = { ...STILL, across: { x: 0, y: -1 } };
    expect(Part.place("M0 0A2 2 0 0 1 4 0", mirror).d).toBe("M0 0A2 2 0 0 0 4 0");
  });

  it("should close a path back to the start of its last subpath", () => {
    const { d } = Part.place("M0 0H1V1ZM5 5H6Z", at(0, 0));
    expect(d).toBe("M0 0L1 0L1 1ZM5 5L6 5Z");
  });

  it("should hold each point and arc in its box", () => {
    const { box: b } = Part.place("M0 0A1 1 0 1 0 2 0", at(10, 10));
    expect(box.contains(b, { x: 11, y: 11 })).toBe(true);
    expect(box.contains(b, { x: 11, y: 9 })).toBe(true);
  });

  it("should place nothing for empty path data", () => {
    expect(Part.place("", at(1, 1))).toEqual({ d: "", box: box.ZERO });
  });

  it("should throw on a relative command", () => {
    expect(() => Part.place("M0 0l1 1", STILL)).toThrow(/cannot read/);
  });

  it("should throw on a curve command", () => {
    expect(() => Part.place("M0 0C1 1 2 2 3 3", STILL)).toThrow(/cannot read/);
  });

  it("should throw on path data that starts with no command it reads", () => {
    expect(() => Part.place("m0 0", STILL)).toThrow(/cannot read/);
  });

  it("should throw on an elliptical arc", () => {
    expect(() => Part.place("M0 0A1 2 0 0 1 2 0", STILL)).toThrow(/elliptical/);
  });
});

describe("Part.bounds", () => {
  it("should hold every point of the path data, grown by half a pixel", () => {
    const b = Part.bounds("M0,0L10,0L10,5Z");
    expect([box.left(b), box.top(b), box.right(b), box.bottom(b)]).toEqual([
      -2, -2, 12, 7,
    ]);
  });

  it("should read H and V from the point before them", () => {
    const b = Part.bounds("M1 1H9V4");
    expect([box.right(b), box.bottom(b)]).toEqual([11, 6]);
  });

  it("should grow by half the stroke", () => {
    const b = Part.bounds("M0 0L10 0", { stroke: 2 });
    expect(box.top(b)).toBe(-3);
  });

  it("should grow by the radius of an arc of at most a half turn", () => {
    const b = Part.bounds("M0 0A1 1 0 0 1 2 0");
    expect(box.top(b)).toBe(-3);
  });

  it("should grow by the diameter of a larger arc", () => {
    const b = Part.bounds("M0 0A1 1 0 1 1 2 0");
    expect(box.top(b)).toBe(-4);
  });

  it("should hold the control points of a curve", () => {
    const b = Part.bounds("M0 0Q5 10 10 0");
    expect(box.bottom(b)).toBe(12);
  });

  it("should grow by half a pixel in the units of the drawing", () => {
    const b = Part.bounds("M0 0L10 0", { perPixel: 0.5 });
    expect(box.top(b)).toBe(-1);
  });

  it("should read H and V after a close from the start of the closed path", () => {
    const b = Part.bounds("M0 0H1V8ZH5");
    expect([box.right(b), box.bottom(b)]).toEqual([7, 10]);
    expect(box.top(Part.bounds("M0 0H1V8ZH5"))).toBe(-2);
  });

  it("should throw on a relative command", () => {
    expect(() => Part.bounds("M0 0l1 1")).toThrow(/cannot read/);
  });

  it("should throw on text before the first command", () => {
    expect(() => Part.bounds("0 0L1 1")).toThrow(/cannot read/);
  });
});

describe("Part.join", () => {
  it("should join pieces of one paint that touch nothing", () => {
    const joined = Part.join([piece("a", at(0, 0)), piece("a", at(10, 0))]);
    expect(joined).toEqual([
      { paint: "a", d: "M0 0L2 0L2 2L0 2ZM10 0L12 0L12 2L10 2Z" },
    ]);
  });

  it("should join each paint into its own path in paint order", () => {
    const joined = Part.join([
      piece("a", at(0, 0)),
      piece("b", at(0, 10)),
      piece("a", at(10, 0)),
      piece("b", at(10, 10)),
    ]);
    expect(joined.map(({ paint }) => paint)).toEqual(["a", "b"]);
  });

  it("should keep apart pieces of one paint that overlap", () => {
    const joined = Part.join([piece("a", at(0, 0)), piece("a", at(1, 1))]);
    expect(joined.map(({ paint }) => paint)).toEqual(["a", "a"]);
  });

  it("should keep a piece after a piece of another paint that it overlaps", () => {
    const joined = Part.join([
      piece("a", at(0, 0)),
      piece("b", at(10, 0)),
      piece("a", at(11, 1)),
    ]);
    expect(joined.map(({ paint }) => paint)).toEqual(["a", "b", "a"]);
  });

  it("should drop pieces with no path data", () => {
    expect(Part.join([{ paint: "a", ...Part.place("", STILL) }])).toEqual([]);
  });
});
