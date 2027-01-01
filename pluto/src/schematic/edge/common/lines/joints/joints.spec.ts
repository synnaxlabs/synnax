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

import { joints } from "@/schematic/edge/common/lines/joints";
import { Tube } from "@/schematic/tube";

const tube = (key: string, width: number, ...points: xy.XY[]): joints.Tube => ({
  key,
  width,
  inner: width,
  points,
  radius: Math.max(6, width),
});

/** jacketed builds a tube whose jacket is 9 wider than the tube inside it. */
const jacketed = (key: string, inner: number, ...points: xy.XY[]): joints.Tube => ({
  ...tube(key, inner + 9, ...points),
  inner,
});

/** FILLET is the radius of the inside corners of a tee. */
const FILLET = 3;

/** TAPER is the length of the taper where two sizes meet. */
const TAPER = 6;

/** corners reads the corners of a patch outline. */
const corners = (d: string): xy.XY[] =>
  [...d.matchAll(/(-?[\d.]+(?:e-?\d+)?),(-?[\d.]+(?:e-?\d+)?)/g)].map(([, x, y]) => ({
    x: Number(x),
    y: Number(y),
  }));

const P = { x: 100, y: 0 };
const LEFT = { x: 0, y: 0 };
const RIGHT = { x: 200, y: 0 };
const UP = { x: 100, y: -100 };
const DOWN = { x: 100, y: 100 };

describe("meet", () => {
  describe("a tee", () => {
    const tee = (width = 10): Map<string, joints.Joint> =>
      joints.meet([
        tube("a", width, LEFT, P),
        tube("b", width, P, RIGHT),
        tube("c", width, P, DOWN),
      ]);

    it("should round both inside corners in the branch", () => {
      const met = tee();
      expect(met.get("c")?.shapes).toHaveLength(2);
      expect(met.get("a")?.shapes ?? []).toEqual([]);
      expect(met.get("b")?.shapes ?? []).toEqual([]);
    });

    it("should draw each fillet tangent to the walls of both lines", () => {
      const [fillet] = tee().get("c")!.shapes;
      // The corner between the main on the right and the branch below.
      const center = { x: 107.25, y: 7.25 };
      const [outerStart, outerEnd, innerStart, innerEnd] = corners(fillet.wall).filter(
        (_, i) => i !== 1 && i !== 4,
      );
      const from = (p: xy.XY): number => Math.hypot(p.x - center.x, p.y - center.y);
      expect(from(outerStart)).toBeCloseTo(3 + Tube.WALL / 2);
      expect(from(outerEnd)).toBeCloseTo(3 + Tube.WALL / 2);
      expect(from(innerStart)).toBeCloseTo(3 - Tube.WALL / 2);
      expect(from(innerEnd)).toBeCloseTo(3 - Tube.WALL / 2);
      // The arc leaves the inside of the main's wall and the inside of the branch's.
      expect(outerStart).toEqual({ x: 107.25, y: 5 - Tube.WALL });
      expect(outerEnd).toEqual({ x: 100 + 5 - Tube.WALL, y: 7.25 });
    });

    it("should overlap both pipe bores inside each fillet to prevent seams", () => {
      const [fillet] = tee().get("c")!.shapes;
      const [corner] = corners(fillet.bore);
      expect(corner.x).toBeLessThan(103.5);
      expect(corner.y).toBeLessThan(3.5);
      expect(fillet.jacket).toBe(false);
    });

    it("should start the branch's tint at the edge of the main's bore", () => {
      const met = tee(14);
      expect(met.get("c")!.ends[0].stop).toBe(7 - Tube.WALL);
      expect(met.get("a")?.ends[1].stop ?? 0).toBe(0);
    });

    it("should run the main's first line under the second, so no seam shows", () => {
      const met = tee();
      expect(met.get("a")!.ends[1].overlap).toBeGreaterThan(0);
      expect(met.get("b")?.ends[0].overlap ?? 0).toBe(0);
    });

    it("should taper a thinner half of the main past the branch's fillets", () => {
      const met = joints.meet([
        tube("a", 14, LEFT, P),
        tube("b", 10, P, RIGHT),
        tube("c", 10, P, DOWN),
      ]);
      const [taper] = met.get("b")!.shapes;
      const xs = corners(taper.wall).map((p) => p.x);
      // The taper holds the main wide past the branch's half width and fillet.
      const from = 100 + 5 - Tube.WALL / 2 + FILLET;
      expect(xs).toContain(from);
      expect(Math.max(...xs)).toBe(from + TAPER);
      expect(met.get("c")!.shapes).toHaveLength(2);
    });

    it("should record how far the thin half of a main tapers", () => {
      const met = joints.meet([
        tube("a", 14, LEFT, P),
        tube("b", 10, P, RIGHT),
        tube("c", 10, P, DOWN),
      ]);
      const from = 5 - Tube.WALL / 2 + FILLET;
      expect(met.get("b")!.ends[0].reach).toBe(from + TAPER);
    });

    it("should end the taper of the main where its next corner starts to curve", () => {
      const met = joints.meet([
        tube("a", 14, LEFT, P),
        tube("b", 10, P, { x: 108, y: 0 }, { x: 108, y: -60 }),
        tube("c", 10, P, DOWN),
      ]);
      const [taper] = met.get("b")!.shapes;
      // The corner of b has radius 10, held to half of its 8 long first segment.
      expect(Math.max(...corners(taper.wall).map((p) => p.x))).toBe(104);
    });

    it("should round the jackets and the tubes of jacketed lines", () => {
      const met = joints.meet([
        jacketed("a", 10, LEFT, P),
        jacketed("b", 10, P, RIGHT),
        jacketed("c", 10, P, DOWN),
      ]);
      const shapes = met.get("c")!.shapes;
      expect(shapes.map((s) => s.jacket)).toEqual([true, false, true, false]);
    });

    it("should round a plain branch as a jacket where the main holds a jacket's size", () => {
      const met = joints.meet([
        jacketed("a", 10, LEFT, P),
        tube("b", 10, P, RIGHT),
        tube("c", 10, P, DOWN),
      ]);
      const shapes = met.get("c")!.shapes;
      // Each corner rounds the jacket's size, then the tubes inside it.
      expect(shapes.filter((s) => s.jacket)).toHaveLength(2);
      expect(shapes.filter((s) => !s.jacket)).toHaveLength(2);
    });

    it("should round a jacket into a plain branch, and the tubes inside", () => {
      const met = joints.meet([
        jacketed("a", 10, LEFT, P),
        jacketed("b", 10, P, RIGHT),
        tube("c", 10, P, DOWN),
      ]);
      const shapes = met.get("c")!.shapes;
      expect(shapes.map((s) => s.jacket)).toEqual([true, false, true, false]);
    });
  });

  describe("a cross", () => {
    it("should take the wider pair as the main", () => {
      const met = joints.meet([
        tube("a", 10, LEFT, P),
        tube("b", 10, P, RIGHT),
        tube("c", 14, P, DOWN),
        tube("d", 14, UP, P),
      ]);
      expect(met.get("a")!.ends[1].stop).toBe(7 - Tube.WALL);
      expect(met.get("b")!.ends[0].stop).toBe(7 - Tube.WALL);
      expect(met.get("c")?.ends[0].stop ?? 0).toBe(0);
    });

    it("should take the level pair as the main when both pairs are one size", () => {
      const met = joints.meet([
        tube("a", 10, LEFT, P),
        tube("b", 10, P, RIGHT),
        tube("c", 10, P, DOWN),
        tube("d", 10, UP, P),
      ]);
      expect(met.get("c")!.ends[0].stop).toBe(5 - Tube.WALL);
      expect(met.get("d")!.ends[1].stop).toBe(5 - Tube.WALL);
      expect(met.get("c")!.shapes).toHaveLength(2);
      expect(met.get("d")!.shapes).toHaveLength(2);
    });
  });

  it("should give two lines of one size that meet at a corner half a bend each", () => {
    const met = joints.meet([tube("a", 10, LEFT, P), tube("b", 10, P, DOWN)]);
    expect(met.get("a")!.ends[1].bend).toEqual({
      toward: { x: 0, y: 1 },
      radius: 10,
      share: "half",
    });
    expect(met.get("b")!.ends[0].bend).toEqual({
      toward: { x: -1, y: 0 },
      radius: 10,
      share: "half",
    });
  });

  it("should bend a size step in the wide line and taper the thin line past it", () => {
    const met = joints.meet([tube("a", 10, LEFT, P), tube("b", 14, P, DOWN)]);
    expect(met.get("b")!.ends[0].bend?.share).toBe("whole");
    expect(met.get("a")!.ends[1].bend?.share).toBe("none");
    const [taper] = met.get("a")!.shapes;
    const wall = corners(taper.wall);
    // The taper starts at the wide size where the corner ends, 14 back from P.
    expect(Math.max(...wall.map((p) => p.y))).toBe(7);
    expect(wall.filter((p) => p.x === 100 - 14).map((p) => Math.abs(p.y))).toEqual([
      7, 7,
    ]);
    expect(wall.filter((p) => p.x === 100 - 14 - TAPER).map((p) => p.y)).toEqual([
      5, -5,
    ]);
    // The thin line's taper reaches past the corner by its own length.
    expect(met.get("a")!.ends[1].reach).toBe(14 + TAPER);
  });

  it("should bend less where a line is too short for the radius", () => {
    const met = joints.meet([
      tube("a", 10, { x: 90, y: 0 }, P),
      tube("b", 10, P, DOWN),
    ]);
    expect(met.get("a")!.ends[1].bend?.radius).toBe(5);
  });

  it("should overlap two lines of one size that meet head on", () => {
    const met = joints.meet([tube("a", 10, LEFT, P), tube("b", 10, P, RIGHT)]);
    expect(met.get("a")!.ends[1]).toEqual({ overlap: 1, stop: 0, reach: 0 });
    expect(met.get("a")!.shapes).toEqual([]);
    expect(met.has("b")).toBe(false);
  });

  it("should taper a thin line that meets a wide one head on", () => {
    const met = joints.meet([tube("a", 14, LEFT, P), tube("b", 10, P, RIGHT)]);
    const [taper] = met.get("b")!.shapes;
    const wall = corners(taper.wall);
    expect(Math.max(...wall.map((p) => p.y))).toBe(7);
    expect(wall.filter((p) => p.x === 100 + TAPER).map((p) => p.y)).toEqual([-5, 5]);
    expect(met.has("a")).toBe(false);
  });

  it("should leave lines that leave a point the same way", () => {
    const met = joints.meet([
      tube("a", 10, P, RIGHT),
      tube("b", 10, P, { x: 150, y: 0 }),
    ]);
    expect(met.size).toBe(0);
  });

  it("should leave a line that ends alone", () => {
    expect(joints.meet([tube("a", 10, LEFT, P)]).size).toBe(0);
  });

  it("should join ends a fraction of a unit apart", () => {
    const met = joints.meet([
      tube("a", 10, LEFT, P),
      tube("b", 10, { x: 100.1, y: 0 }, { x: 100.1, y: 100 }),
    ]);
    expect(met.get("a")!.ends[1].bend).toEqual({
      toward: { x: 0, y: 1 },
      radius: 10,
      share: "half",
    });
  });
});

describe("centerline", () => {
  const OPEN: joints.End = { overlap: 0, stop: 0, reach: 0 };
  const across = [LEFT, P];

  it("should draw a line with no joint as a rounded path", () => {
    expect(joints.centerline(across, 10)).toBe("M0,0L100,0");
  });

  it("should run an end on past its point by its overlap", () => {
    expect(
      joints.centerline(across, 10, [OPEN, { overlap: 1, stop: 0, reach: 0 }]),
    ).toBe("M0,0L101,0");
  });

  it("should start the tint at an end's stop, and the walls at its point", () => {
    const ends: [joints.End, joints.End] = [{ overlap: 0, stop: 3.5, reach: 0 }, OPEN];
    expect(joints.centerline(across, 10, ends)).toBe("M0,0L100,0");
    expect(joints.centerline(across, 10, ends, true)).toBe("M3.5,0L100,0");
  });

  it("should split a corner between two lines at its middle", () => {
    const met = joints.meet([tube("a", 10, LEFT, P), tube("b", 10, P, DOWN)]);
    const a = joints.centerline([LEFT, P], 10, met.get("a")!.ends);
    const b = joints.centerline([P, DOWN], 10, met.get("b")!.ends);
    // The first line runs past the middle, under the second.
    expect(a).toMatch(/^M0,0L90,0Q95,0 97\.5,2\.5L/);
    expect(b).toBe("M97.5,2.5Q100,5 100,10M100,10L100,100");
  });

  it("should draw the whole corner of a size step in the wide line", () => {
    const met = joints.meet([tube("a", 10, LEFT, P), tube("b", 14, P, DOWN)]);
    const a = joints.centerline([LEFT, P], 10, met.get("a")!.ends);
    const b = joints.centerline([P, DOWN], 14, met.get("b")!.ends);
    expect(a).toBe("M0,0L86,0");
    expect(b).toBe("M86,0Q100,0 100,14M100,14L100,100");
  });
});

describe("bridge", () => {
  const over = tube("o", 10, { x: 0, y: 50 }, { x: 100, y: 50 });

  it("should cut a box across the line passed over, clear of each side", () => {
    const patch = joints.bridge(over, {
      at: { x: 50, y: 50 },
      under: 10,
      direction: { x: 0, y: 1 },
    });
    expect(patch).toEqual([
      { x: 44, y: 42 },
      { x: 56, y: 42 },
      { x: 56, y: 58 },
      { x: 44, y: 58 },
    ]);
  });

  it("should reach further along the line on top, and no wider", () => {
    const crossing = { at: { x: 50, y: 50 }, under: 10, direction: { x: 0, y: 1 } };
    expect(joints.bridge(over, crossing, 2)).toEqual([
      { x: 42, y: 42 },
      { x: 58, y: 42 },
      { x: 58, y: 58 },
      { x: 42, y: 58 },
    ]);
  });

  it("should run the sides of the cut along a line passed over at a slant", () => {
    const direction = { x: Math.SQRT1_2, y: Math.SQRT1_2 };
    const [a, b, c, d] = joints.bridge(over, {
      at: { x: 50, y: 50 },
      under: 10,
      direction,
    });
    expect([a.y, b.y, c.y, d.y]).toEqual([42, 42, 58, 58]);
    expect(c.x - b.x).toBeCloseTo(c.y - b.y);
    expect(d.x - a.x).toBeCloseTo(d.y - a.y);
    expect(b.x - a.x).toBeCloseTo(12 * Math.SQRT2);
  });

  it("should wind every cut the same way", () => {
    const back = tube("o", 10, { x: 100, y: 50 }, { x: 0, y: 50 });
    const at = { x: 50, y: 50 };
    const area = (p: xy.XY[]): number =>
      p.reduce((s, q, i) => {
        const r = p[(i + 1) % p.length];
        return s + q.x * r.y - r.x * q.y;
      }, 0);
    const up = { x: 0, y: -1 };
    const down = { x: 0, y: 1 };
    const signs = [
      joints.bridge(over, { at, under: 10, direction: down }),
      joints.bridge(over, { at, under: 10, direction: up }),
      joints.bridge(back, { at, under: 10, direction: down }),
    ].map((p) => Math.sign(area(p)));
    expect(new Set(signs).size).toBe(1);
  });
});

describe("cover", () => {
  const patch = (x: number, y: number, slant = 0): xy.XY[] => [
    { x, y },
    { x: x + 12, y },
    { x: x + 12 + slant, y: y + 16 },
    { x: x + slant, y: y + 16 },
  ];
  const inside = (d: string, at: xy.XY): number =>
    d.split("Z").filter((part) => {
      const p = corners(part);
      return (
        p.length > 0 &&
        p.every((a, i) => {
          const b = p[(i + 1) % p.length];
          return (b.x - a.x) * (at.y - a.y) - (b.y - a.y) * (at.x - a.x) > 0;
        })
      );
    }).length;

  it("should draw patches that stay apart or only touch as they are", () => {
    expect(joints.cover([patch(0, 0), patch(12, 0), patch(40, 0)])).toBe(
      "M0,0L12,0L12,16L0,16ZM12,0L24,0L24,16L12,16ZM40,0L52,0L52,16L40,16Z",
    );
  });

  it("should draw a patch once however many copies of it there are", () => {
    const copies = Array.from({ length: 40 }, () => patch(0, 0));
    expect(joints.cover(copies)).toBe("M0,0L12,0L12,16L0,16Z");
  });

  it("should cover each point of patches that overlap exactly once", () => {
    const patches = [patch(0, 0), patch(5, 3, 9), patch(8, -6, -7), patch(3, 9)];
    const d = joints.cover(patches);
    for (let x = -10.37; x < 40; x += 1.13)
      for (let y = -10.61; y < 40; y += 1.17) {
        const at = { x, y };
        const covered = patches.some((p) => inside(joints.cover([p]), at) > 0);
        expect(inside(d, at)).toBe(covered ? 1 : 0);
      }
  });
});
