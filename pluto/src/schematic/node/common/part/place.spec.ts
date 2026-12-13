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

const STILL: Part.Frame = {
  origin: { x: 0, y: 0 },
  along: { x: 1, y: 0 },
  across: { x: 0, y: 1 },
};

const at = (x: number, y: number): Part.Frame => ({ ...STILL, origin: { x, y } });

describe("Part.place", () => {
  it("should move path data to the frame's origin", () => {
    expect(Part.place("M0 0L1 2Z", at(10, 20))).toBe("M10 20L11 22Z");
  });

  it("should draw H and V as lines along the frame's axes", () => {
    const up: Part.Frame = {
      origin: { x: 5, y: 5 },
      along: { x: 0, y: -1 },
      across: { x: 1, y: 0 },
    };
    expect(Part.place("M0 0H2V3", up)).toBe("M5 5L5 3L8 3");
  });

  it("should scale the radius of an arc with the frame", () => {
    const half: Part.Frame = {
      ...STILL,
      along: { x: 0.5, y: 0 },
      across: { x: 0, y: 0.5 },
    };
    expect(Part.place("M0 0A2 2 0 0 1 4 0", half)).toBe("M0 0A1 1 0 0 1 2 0");
  });

  it("should turn an arc the other way in a frame that mirrors", () => {
    const mirror: Part.Frame = { ...STILL, across: { x: 0, y: -1 } };
    expect(Part.place("M0 0A2 2 0 0 1 4 0", mirror)).toBe("M0 0A2 2 0 0 0 4 0");
  });

  it("should close a path back to the start of its last subpath", () => {
    expect(Part.place("M0 0H1V1ZM5 5H6Z", at(0, 0))).toBe("M0 0L1 0L1 1ZM5 5L6 5Z");
  });

  it("should place nothing for empty path data", () => {
    expect(Part.place("", at(1, 1))).toBe("");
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
