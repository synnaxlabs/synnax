// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { fittings } from "@/schematic/edge/common/lines/fittings";

/** ends reads the end point of each command of a path of M, L, H, V, A, and Z. */
const ends = (d: string): Array<{ x: number; y: number }> => {
  const out: Array<{ x: number; y: number }> = [];
  let at = { x: 0, y: 0 };
  for (const [, cmd, args] of d.matchAll(/([MLHVAZ])([^MLHVAZ]*)/g)) {
    const v = args
      .trim()
      .split(/[\s,]+/)
      .filter(Boolean)
      .map(Number);
    if (cmd === "H") at = { ...at, x: v[0] };
    else if (cmd === "V") at = { ...at, y: v[0] };
    else if (cmd === "A") at = { x: v[5], y: v[6] };
    else if (cmd !== "Z") at = { x: v[0], y: v[1] };
    out.push(at);
  }
  return out;
};

const ys = (d: string): number[] => ends(d).map(({ y }) => y);

const xs = (d: string): number[] => ends(d).map(({ x }) => x);

/** shapes returns what a look of half width a draws at the start of a line that runs
 * along x from the origin, where the line's units are the look's own frame. */
const shapes = (look: fittings.Look, a: number): Record<string, string> => {
  const line = [
    { x: 0, y: 0 },
    { x: 100, y: 0 },
  ];
  const { walls, over } = fittings.paint([{ look, at: 0 }, undefined], line, a);
  const of = (paint: fittings.Paint): string =>
    over
      .filter((p) => p.paint === paint)
      .map(({ d }) => d)
      .join("");
  return { walls: walls.join(""), over: of("color"), ground: of("ground") };
};

describe("fittings", () => {
  describe("shapes", () => {
    it("should draw nothing for plain ends", () => {
      expect(shapes("plain", 5)).toEqual({ walls: "", over: "", ground: "" });
    });

    it("should stand a weld bead 0.75 out of the walls", () => {
      const { over } = shapes("welded", 5);
      expect(Math.min(...ys(over))).toBe(-5.75);
      expect(Math.max(...ys(over))).toBe(5.75);
      expect(Math.max(...xs(over))).toBe(1.5);
    });

    it("should draw a flange pair 3 out of the walls with a seam of ground", () => {
      const { over, ground } = shapes("flanged", 5);
      expect(over.match(/M/g)).toHaveLength(2);
      expect(Math.min(...ys(over))).toBe(-8);
      expect(Math.max(...xs(over))).toBe(7.5);
      // The seam is as wide as a ring.
      expect([Math.min(...xs(ground)), Math.max(...xs(ground))]).toEqual([2.5, 5]);
    });

    it("should draw only the pipe's ring of a flange whose face the part draws", () => {
      const { walls, over, ground } = shapes("mate", 5);
      expect(walls).toBe("");
      expect(over.match(/M/g)).toHaveLength(1);
      expect([Math.min(...ys(over)), Math.max(...ys(over))]).toEqual([-8, 8]);
      // The seam starts at the pipe's end, under the part's outline, and the ring is as
      // thick as the seam is wide.
      expect([Math.min(...xs(ground)), Math.max(...xs(ground))]).toEqual([-1, 1.5]);
      expect([Math.min(...xs(over)), Math.max(...xs(over))]).toEqual([1.5, 4]);
    });

    it("should draw a socket in the pipe's walls", () => {
      const { walls, over } = shapes("socket_weld", 5);
      expect(over).toBe("");
      expect(Math.max(...ys(walls))).toBe(6.5);
    });

    it.each(["tri_clamp", "grooved", "compression"] as const)(
      "should draw a %s over the pipe",
      (fitting) => {
        const { over } = shapes(fitting, 5);
        expect(Math.min(...ys(over))).toBeLessThan(-5);
      },
    );
  });

  describe("paint", () => {
    const points = [
      { x: 10, y: 0 },
      { x: 50, y: 0 },
      { x: 50, y: 40 },
    ];
    const welded: fittings.Fitting = { look: "welded", at: 1 };
    const span = (v: number[]): number[] => [Math.min(...v), Math.max(...v)];

    it("should draw a look from a distance past the first point into the line", () => {
      const { over } = fittings.paint([welded, undefined], points, 5);
      expect(over).toHaveLength(1);
      expect(span(xs(over[0].d))).toEqual([11, 12.5]);
      expect(span(ys(over[0].d))).toEqual([-5.75, 5.75]);
    });

    it("should draw a look from before the last point back into the line", () => {
      const { over } = fittings.paint([undefined, welded], points, 5);
      expect(span(xs(over[0].d))).toEqual([44.25, 55.75]);
      expect(span(ys(over[0].d))).toEqual([37.5, 39]);
    });

    it("should draw a look for its own half width over the line's", () => {
      const { over } = fittings.paint([{ ...welded, half: 8 }, undefined], points, 5);
      expect(Math.max(...ys(over[0].d))).toBe(8.75);
    });

    it("should draw the color of both ends in one path, then their ground", () => {
      const flanged: fittings.Fitting = { look: "flanged", at: 1 };
      const { over } = fittings.paint([flanged, flanged], points, 5);
      expect(over.map(({ paint }) => paint)).toEqual(["color", "ground"]);
      // Two rings at each end.
      expect(over[0].d.match(/M/g)).toHaveLength(4);
      expect(over[1].d.match(/M/g)).toHaveLength(2);
    });

    it("should keep the paint order of ends that touch", () => {
      const flanged: fittings.Fitting = { look: "flanged", at: 1 };
      const short = [
        { x: 0, y: 0 },
        { x: 12, y: 0 },
      ];
      const { over } = fittings.paint([flanged, flanged], short, 5);
      expect(over.map(({ paint }) => paint)).toEqual([
        "color",
        "ground",
        "color",
        "ground",
      ]);
    });

    it("should join the walls of both ends", () => {
      const olet: fittings.Fitting = { look: "olet", at: 1 };
      const { walls, over } = fittings.paint([olet, olet], points, 5);
      expect(walls).toHaveLength(1);
      expect(walls[0].match(/M/g)).toHaveLength(2);
      expect(over).toEqual([]);
    });

    it("should draw nothing for plain ends", () => {
      const plain: fittings.Fitting = { look: "plain", at: 1 };
      expect(fittings.paint([plain, plain], points, 5)).toEqual({
        walls: [],
        over: [],
      });
    });

    it("should draw nothing on a line with no length", () => {
      expect(fittings.paint([welded, welded], [points[0], points[0]], 5)).toEqual({
        walls: [],
        over: [],
      });
    });
  });

  describe("armAt", () => {
    it("should start a look past the fillets of the widest arm", () => {
      expect(fittings.armAt("welded", 5)).toBe(7.5);
    });

    it("should start a tall look far enough out to clear the next arm", () => {
      expect(fittings.armAt("grooved", 5)).toBe(11);
    });
  });

  describe("tee bodies", () => {
    it("should flare an olet out of the run's wall", () => {
      const { walls } = shapes("olet", 5);
      expect(Math.min(...ys(walls))).toBe(-8);
      expect(Math.max(...xs(walls))).toBe(4);
    });

    it("should draw a block as a square of the given half side", () => {
      const { over } = shapes("block", 8.5);
      expect(Math.min(...xs(over))).toBe(-8.5);
      expect(Math.max(...ys(over))).toBe(8.5);
    });
  });
});
