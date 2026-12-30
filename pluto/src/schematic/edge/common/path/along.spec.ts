// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Path } from "@/schematic/edge/common/path";

const at = (x: number, y: number): xy.XY => ({ x, y });

/** L runs right from (0, 0) to (100, 0), then down to (100, 50). */
const L = [at(0, 0), at(100, 0), at(100, 50)];

describe("Path", () => {
  describe("lengthOf", () => {
    it("should add the lengths of the parts", () => {
      expect(Path.lengthOf(L)).toBe(150);
    });

    it("should be zero for a single point", () => {
      expect(Path.lengthOf([at(5, 5)])).toBe(0);
    });
  });

  describe("nearest", () => {
    it("should find the part nearest a point and the length along to it", () => {
      expect(Path.nearest(L, at(90, 20))).toEqual({ part: 1, at: 120 });
      expect(Path.nearest(L, at(30, -8))).toEqual({ part: 0, at: 30 });
    });

    it("should skip a part with no length", () => {
      expect(Path.nearest([at(0, 0), at(0, 0), at(0, 40)], at(3, 10))).toEqual({
        part: 1,
        at: 10,
      });
    });

    it("should be null for a path with no length", () => {
      expect(Path.nearest([at(0, 0), at(0, 0)], at(3, 10))).toBeNull();
    });
  });

  describe("pointAt", () => {
    it("should walk a length along the parts", () => {
      expect(Path.pointAt(L, 24)).toEqual(at(24, 0));
      expect(Path.pointAt(L, 124)).toEqual(at(100, 24));
    });

    it("should stop at the ends", () => {
      expect(Path.pointAt(L, -10)).toEqual(at(0, 0));
      expect(Path.pointAt(L, 400)).toEqual(at(100, 50));
    });
  });
});

describe("Path.leave", () => {
  const points = [
    { x: 0, y: 0 },
    { x: 0, y: 0 },
    { x: 30, y: 40 },
    { x: 30, y: 60 },
  ];

  it("should leave the first point toward the first point apart from it", () => {
    expect(Path.leave(points, true)).toEqual({
      at: { x: 0, y: 0 },
      u: { x: 0.6, y: 0.8 },
      len: 50,
      next: 2,
    });
  });

  it("should leave the last point back into the path", () => {
    expect(Path.leave(points, false)).toEqual({
      at: { x: 30, y: 60 },
      u: { x: 0, y: -1 },
      len: 20,
      next: 2,
    });
  });

  it("should return null for a path with no length", () => {
    expect(Path.leave(points.slice(0, 2), true)).toBeNull();
  });
});
