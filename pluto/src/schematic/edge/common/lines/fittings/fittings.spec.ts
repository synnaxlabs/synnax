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

describe("fittings", () => {
  describe("shapes", () => {
    it("should draw nothing for plain ends", () => {
      expect(fittings.shapes("plain", 5)).toEqual({ walls: "", over: "", ground: "" });
    });

    it("should stand a weld bead 0.75 out of the walls", () => {
      const { over } = fittings.shapes("welded", 5);
      expect(Math.min(...ys(over))).toBe(-5.75);
      expect(Math.max(...ys(over))).toBe(5.75);
      expect(Math.max(...xs(over))).toBe(1.5);
    });

    it("should draw a flange pair 3 out of the walls with a seam of ground", () => {
      const { over, ground } = fittings.shapes("flanged", 5);
      expect(over.match(/M/g)).toHaveLength(2);
      expect(Math.min(...ys(over))).toBe(-8);
      expect(Math.max(...xs(over))).toBe(7.5);
      // The seam is as wide as a ring.
      expect([Math.min(...xs(ground)), Math.max(...xs(ground))]).toEqual([2.5, 5]);
    });

    it("should draw only the pipe's ring of a flange whose face the part draws", () => {
      const { walls, over, ground } = fittings.shapes("mate", 5);
      expect(walls).toBe("");
      expect(over.match(/M/g)).toHaveLength(1);
      expect([Math.min(...ys(over)), Math.max(...ys(over))]).toEqual([-8, 8]);
      // The seam starts at the pipe's end, under the part's outline, and the ring is as
      // thick as the seam is wide.
      expect([Math.min(...xs(ground)), Math.max(...xs(ground))]).toEqual([-1, 1.5]);
      expect([Math.min(...xs(over)), Math.max(...xs(over))]).toEqual([1.5, 4]);
    });

    it("should draw a socket in the pipe's walls", () => {
      const { walls, over } = fittings.shapes("socket_weld", 5);
      expect(over).toBe("");
      expect(Math.max(...ys(walls))).toBe(6.5);
    });

    it.each(["tri_clamp", "grooved", "compression"] as const)(
      "should draw a %s over the pipe",
      (fitting) => {
        const { over } = fittings.shapes(fitting, 5);
        expect(Math.min(...ys(over))).toBeLessThan(-5);
      },
    );
  });

  describe("frame", () => {
    const points = [
      { x: 10, y: 0 },
      { x: 50, y: 0 },
      { x: 50, y: 40 },
    ];

    it("should run x from a distance past the first point into the line", () => {
      expect(fittings.frame(points, true, 1)).toBe("matrix(1 0 0 1 11 0)");
    });

    it("should run x from a distance before the last point back into the line", () => {
      expect(fittings.frame(points, false, 1)).toBe("matrix(0 -1 1 0 50 39)");
    });

    it("should give no frame for a line with no length", () => {
      expect(fittings.frame([points[0], points[0]], true, 1)).toBeNull();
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
      const { walls } = fittings.shapes("olet", 5);
      expect(Math.min(...ys(walls))).toBe(-8);
      expect(Math.max(...xs(walls))).toBe(4);
    });

    it("should draw a block as a square of the given half side", () => {
      const { over } = fittings.shapes("block", 8.5);
      expect(Math.min(...xs(over))).toBe(-8.5);
      expect(Math.max(...ys(over))).toBe(8.5);
    });
  });
});
