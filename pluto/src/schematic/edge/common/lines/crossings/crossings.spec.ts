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

import { Crossings } from "@/schematic/edge/common/lines/crossings";

const run = (key: string, width: number, ...points: xy.XY[]): Crossings.Run => ({
  key,
  width,
  points,
});

const horizontal = (key: string, width = 10, y = 50): Crossings.Run =>
  run(key, width, { x: 0, y }, { x: 100, y });

const vertical = (key: string, width = 10, x = 50): Crossings.Run =>
  run(key, width, { x, y: 0 }, { x, y: 100 });

const ACROSS = { x: 1, y: 0 };
const DOWN = { x: 0, y: 1 };
const SLANT = { x: expect.closeTo(Math.SQRT1_2), y: expect.closeTo(Math.SQRT1_2) };

describe("Crossings.cross", () => {
  it("should bridge the horizontal line over a vertical line as wide", () => {
    expect(Crossings.cross([vertical("v"), horizontal("h")])).toEqual({
      bridges: new Map([["h", [{ at: { x: 50, y: 50 }, under: 10, direction: DOWN }]]]),
      gaps: new Map([["v", [{ at: { x: 50, y: 50 }, over: 10, direction: ACROSS }]]]),
    });
  });

  it("should bridge the wider line over the thinner", () => {
    expect(Crossings.cross([vertical("v", 14), horizontal("h", 8)]).bridges).toEqual(
      new Map([["v", [{ at: { x: 50, y: 50 }, under: 8, direction: ACROSS }]]]),
    );
  });

  it("should bridge the line of higher rank over a wider line", () => {
    const thin = { ...horizontal("h", 8), rank: 1 };
    expect(Crossings.cross([vertical("v", 14), thin]).bridges).toEqual(
      new Map([["h", [{ at: { x: 50, y: 50 }, under: 14, direction: DOWN }]]]),
    );
  });

  it("should bridge a steep line of higher rank over a flat line", () => {
    const steep = { ...vertical("v"), rank: 2 };
    expect(Crossings.cross([steep, { ...horizontal("h"), rank: 1 }]).bridges).toEqual(
      new Map([["v", [{ at: { x: 50, y: 50 }, under: 10, direction: ACROSS }]]]),
    );
  });

  it("should not bridge a line that ends on another", () => {
    const tee = run("tee", 10, { x: 50, y: 50 }, { x: 50, y: 100 });
    expect(Crossings.cross([horizontal("h"), tee]).bridges.size).toBe(0);
  });

  it("should not bridge a line over itself", () => {
    const loop = run(
      "loop",
      10,
      { x: 0, y: 50 },
      { x: 100, y: 50 },
      { x: 100, y: 100 },
      { x: 50, y: 100 },
      { x: 50, y: 0 },
    );
    expect(Crossings.cross([loop]).bridges.size).toBe(0);
  });

  it("should bridge each crossing of a line", () => {
    expect(
      Crossings.cross([vertical("a", 10, 25), vertical("b", 10, 75), horizontal("h")])
        .bridges,
    ).toEqual(
      new Map([
        [
          "h",
          [
            { at: { x: 25, y: 50 }, under: 10, direction: DOWN },
            { at: { x: 75, y: 50 }, under: 10, direction: DOWN },
          ],
        ],
      ]),
    );
  });

  describe("slanted parts", () => {
    const slant = run("s", 10, { x: 0, y: 0 }, { x: 100, y: 100 });

    it("should bridge a horizontal line over a slanted line as wide", () => {
      expect(Crossings.cross([slant, horizontal("h")])).toEqual({
        bridges: new Map([
          ["h", [{ at: { x: 50, y: 50 }, under: 10, direction: SLANT }]],
        ]),
        gaps: new Map([["s", [{ at: { x: 50, y: 50 }, over: 10, direction: ACROSS }]]]),
      });
    });

    it("should bridge a slanted line over a vertical line as wide", () => {
      expect(Crossings.cross([vertical("v"), slant]).bridges).toEqual(
        new Map([["s", [{ at: { x: 50, y: 50 }, under: 10, direction: DOWN }]]]),
      );
    });

    it("should bridge one of two slanted lines that cross", () => {
      const back = run("t", 10, { x: 0, y: 100 }, { x: 100, y: 0 });
      const { bridges, gaps } = Crossings.cross([back, slant]);
      expect([...bridges.keys()]).toEqual(["s"]);
      expect([...gaps.keys()]).toEqual(["t"]);
      expect(bridges.get("s")![0].at.x).toBeCloseTo(50);
      expect(bridges.get("s")![0].at.y).toBeCloseTo(50);
    });

    it("should not bridge a slanted line that ends on another", () => {
      const end = run("e", 10, { x: 0, y: 0 }, { x: 50, y: 50 });
      expect(Crossings.cross([end, horizontal("h")]).bridges.size).toBe(0);
    });

    it("should not bridge slanted lines that run side by side", () => {
      const beside = run("b", 10, { x: 10, y: 0 }, { x: 110, y: 100 });
      expect(Crossings.cross([slant, beside]).bridges.size).toBe(0);
    });
  });
});
