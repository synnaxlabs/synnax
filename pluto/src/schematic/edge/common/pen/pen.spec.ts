// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Pen } from "@/schematic/edge/common/pen";

const at = (x: number, y: number): xy.XY => ({ x, y });

const RIGHT = at(1, 0);

const tail = (to: xy.XY, rest: Partial<Pen.TailParams> = {}): xy.XY[] =>
  Pen.tail({
    from: at(0, 0),
    heading: RIGHT,
    leaving: false,
    to,
    posture: "x",
    pull: 8,
    stub: 14,
    ...rest,
  });

describe("Pen", () => {
  describe("tail", () => {
    it("should draw one straight part when the cursor lines up", () => {
      expect(tail(at(100, 3))).toEqual([at(100, 0)]);
    });

    it("should draw one 45° part when the cursor sits on a diagonal", () => {
      expect(tail(at(100, 96))).toEqual([at(98, 98)]);
    });

    it("should bend once at 90°, posture first", () => {
      expect(tail(at(100, 50))).toEqual([at(100, 0), at(100, 50)]);
      expect(tail(at(100, 50), { posture: "y" })).toEqual([at(0, 50), at(100, 50)]);
    });

    it("should never turn straight back on the last part", () => {
      expect(tail(at(-100, 50))).toEqual([at(0, 50), at(-100, 50)]);
    });

    it("should leave a handle straight out along its side", () => {
      expect(tail(at(100, 2), { leaving: true })).toEqual([at(100, 0)]);
      expect(tail(at(100, 50), { leaving: true, posture: "y" })).toEqual([
        at(100, 0),
        at(100, 50),
      ]);
    });

    it("should leave a handle at least a stub before it turns", () => {
      expect(tail(at(-50, 40), { leaving: true })).toEqual([at(14, 0), at(14, 40)]);
    });

    it("should turn 45° a stub out of a handle when the cursor sits on that diagonal", () => {
      expect(tail(at(74, 60), { leaving: true })).toEqual([at(14, 0), at(74, 60)]);
    });
  });

  describe("clean", () => {
    it("should join parts that run along one line", () => {
      expect(Pen.clean([at(0, 0), at(50, 0), at(100, 0), at(100, 50)])).toEqual([
        at(0, 0),
        at(100, 0),
        at(100, 50),
      ]);
    });

    it("should join 45° parts that run along one line", () => {
      expect(Pen.clean([at(0, 0), at(10, 10), at(30, 30)])).toEqual([
        at(0, 0),
        at(30, 30),
      ]);
    });

    it("should drop a part that turns back over the one before it", () => {
      expect(Pen.clean([at(0, 0), at(100, 0), at(60, 0), at(60, 50)])).toEqual([
        at(0, 0),
        at(60, 0),
        at(60, 50),
      ]);
    });

    it("should drop repeated points", () => {
      expect(Pen.clean([at(0, 0), at(0, 0), at(0, 50)])).toEqual([at(0, 0), at(0, 50)]);
    });
  });

  describe("close", () => {
    // A 45° run, a short vertical step, then a 45° cut into a horizontal run.
    const stepped = [
      at(0, 100),
      at(100, 100),
      at(140, 60),
      at(140, 50),
      at(150, 40),
      at(300, 40),
      at(300, 0),
    ];

    it("should snap a slide near the step onto the slide that closes it", () => {
      expect(Pen.close(stepped, 3, 6, 8)).toBeCloseTo(5 * Math.SQRT2);
    });

    it("should merge the two 45° parts once the step closes", () => {
      const by = Pen.close(stepped, 3, 6, 8);
      const merged = Pen.clean(Pen.slide(stepped, 3, by, 14));
      expect(merged).toHaveLength(5);
      for (const [i, p] of [
        at(0, 100),
        at(100, 100),
        at(160, 40),
        at(300, 40),
        at(300, 0),
      ].entries()) {
        expect(merged[i].x).toBeCloseTo(p.x);
        expect(merged[i].y).toBeCloseTo(p.y);
      }
    });

    it("should leave a slide that is not near a closing", () => {
      expect(Pen.close(stepped, 3, -20, 8)).toBe(-20);
    });

    it("should never close a part at an end", () => {
      const points = [at(0, 0), at(10, 10), at(100, 10)];
      expect(Pen.close(points, 1, -9, 8)).toBe(-9);
    });
  });

  describe("slide", () => {
    it("should move a middle part and stretch the parts beside it", () => {
      const points = [at(0, 0), at(50, 0), at(50, 100), at(100, 100)];
      expect(Pen.slide(points, 1, -20, 14)).toEqual([
        at(0, 0),
        at(70, 0),
        at(70, 100),
        at(100, 100),
      ]);
    });

    it("should keep a 45° neighbor at 45°", () => {
      const points = [at(0, 0), at(50, 0), at(100, 50), at(150, 50), at(150, 100)];
      expect(Pen.slide(points, 2, 20, 14)).toEqual([
        at(0, 0),
        at(50, 0),
        at(120, 70),
        at(150, 70),
        at(150, 100),
      ]);
    });

    it("should never stretch a part that runs almost along the slid one", () => {
      // The last part leans 0.3 over 16, so it never meets the slid part nearby.
      const points = [at(84, 255), at(98, 255), at(98, 154), at(98.3, 138)];
      const slid = Pen.slide(points, 1, 5, 14);
      for (const p of slid) {
        expect(p.y).toBeGreaterThanOrEqual(138);
        expect(p.y).toBeLessThanOrEqual(255);
      }
    });

    it("should keep an end on its handle through a new part", () => {
      expect(Pen.slide([at(0, 0), at(100, 0)], 0, 30, 14)).toEqual([
        at(0, 0),
        at(14, 0),
        at(14, 30),
        at(86, 30),
        at(86, 0),
        at(100, 0),
      ]);
    });
  });

  describe("corner", () => {
    it("should move a corner and the parts on each side of it", () => {
      const points = [at(0, 0), at(50, 0), at(50, 100), at(100, 100), at(100, 150)];
      expect(Pen.corner(points, 2, at(20, 30), 14)).toEqual([
        at(0, 0),
        at(70, 0),
        at(70, 130),
        at(100, 130),
        at(100, 150),
      ]);
    });

    it("should keep a 45° part at 45° as its corner moves", () => {
      const points = [at(0, 0), at(50, 0), at(100, 50), at(100, 100), at(150, 100)];
      expect(Pen.corner(points, 2, at(20, 0), 14)).toEqual([
        at(0, 0),
        at(70, 0),
        at(120, 50),
        at(120, 100),
        at(150, 100),
      ]);
    });

    it("should step an end across through a new part to keep it on its handle", () => {
      const points = [at(0, 0), at(50, 0), at(50, 100)];
      expect(Pen.corner(points, 1, at(0, 30), 14)).toEqual([
        at(0, 0),
        at(14, 0),
        at(14, 30),
        at(50, 30),
        at(50, 100),
      ]);
    });
  });

  describe("slidTo", () => {
    it("should return the middle of the part past a 45° neighbor that shortens it", () => {
      const points = [at(0, 0), at(50, 0), at(100, 50), at(150, 50), at(150, 100)];
      expect(Pen.slidTo(points, 2, 40, 14)).toEqual(at(145, 90));
    });

    it("should return the middle of the part past the step at a handle", () => {
      const first = [at(0, 0), at(20, 0), at(20, 100)];
      expect(Pen.slidTo(first, 0, 30, 14)).toEqual(at(17, 30));
      const last = [at(0, 0), at(0, 100), at(20, 100)];
      expect(Pen.slidTo(last, 1, 30, 14)).toEqual(at(3, 130));
      expect(Pen.slidTo([at(0, 0), at(100, 0)], 0, 30, 14)).toEqual(at(50, 30));
    });
  });

  describe("nudge", () => {
    const bent = [at(0, 0), at(50, 0), at(50, 100), at(100, 100)];

    const nudge = (
      points: xy.XY[],
      index: number,
      by: xy.XY,
      corner = false,
    ): xy.XY[] | null => Pen.nudge(points, { index, corner, by, stub: 14 });

    const expectPath = (path: xy.XY[] | null, expected: xy.XY[]): void => {
      expect(path).toHaveLength(expected.length);
      for (const [i, p] of expected.entries()) {
        expect(path?.[i].x).toBeCloseTo(p.x);
        expect(path?.[i].y).toBeCloseTo(p.y);
      }
    };

    it("should move a part sideways only", () => {
      const moved = [at(0, 0), at(56, 0), at(56, 100), at(100, 100)];
      expectPath(nudge(bent, 1, at(6, 0)), moved);
      expectPath(nudge(bent, 1, at(6, 9)), moved);
      expectPath(nudge(bent, 1, at(0, 9)), bent);
    });

    it("should move a corner on both axes", () => {
      expectPath(nudge(bent, 1, at(6, 9), true), [
        at(0, 0),
        at(14, 0),
        at(14, 9),
        at(56, 9),
        at(56, 100),
        at(100, 100),
      ]);
    });

    it("should move a 45° part by the whole step along the axis of the key", () => {
      const slanted = [at(0, 0), at(50, 0), at(100, 50), at(150, 50)];
      expectPath(nudge(slanted, 1, at(6, 0)), [
        at(0, 0),
        at(56, 0),
        at(106, 50),
        at(150, 50),
      ]);
    });

    it("should join the part beside it from half a pixel away, and no further", () => {
      const step = (y: number): xy.XY[] => [
        at(0, 0),
        at(20, 0),
        at(20, 50),
        at(60, 50),
        at(60, y),
        at(100, y),
        at(100, 120),
        at(140, 120),
      ];
      expectPath(nudge(step(60.4), 2, at(0, 10)), [
        at(0, 0),
        at(20, 0),
        at(20, 60.4),
        at(100, 60.4),
        at(100, 120),
        at(140, 120),
      ]);
      expect(nudge(step(60.6), 2, at(0, 10))).toHaveLength(8);
    });

    it("should stop a part a stub from either handle", () => {
      expect(nudge(bent, 1, at(-36, 0))).not.toBeNull();
      expect(nudge(bent, 1, at(-37, 0))).toBeNull();
      expect(nudge(bent, 1, at(36, 0))).not.toBeNull();
      expect(nudge(bent, 1, at(37, 0))).toBeNull();
    });

    it("should let a part that sits closer than a stub move only away", () => {
      const near = [at(0, 0), at(10, 0), at(10, 100), at(100, 100)];
      expect(nudge(near, 1, at(-1, 0))).toBeNull();
      expectPath(nudge(near, 1, at(1, 0)), [
        at(0, 0),
        at(11, 0),
        at(11, 100),
        at(100, 100),
      ]);
    });

    it("should keep a straight line with no room for a stub at each handle", () => {
      expect(nudge([at(0, 0), at(28, 0)], 0, at(0, 6))).toBeNull();
      expect(nudge([at(0, 0), at(29, 0)], 0, at(0, 6))).toHaveLength(6);
    });
  });

  describe("toggleCorner", () => {
    const square = [at(0, 0), at(100, 0), at(100, 100), at(200, 100)];
    const cut = [at(0, 0), at(76, 0), at(100, 24), at(100, 100), at(200, 100)];

    it("should cut a square corner with a 45° part", () => {
      expect(Pen.toggleCorner(square, 1, 14)).toEqual({ points: cut, cut: true });
    });

    it("should square a cut corner from either of its two corners", () => {
      expect(Pen.toggleCorner(cut, 1, 14)).toEqual({ points: square, cut: false });
      expect(Pen.toggleCorner(cut, 2, 14)).toEqual({ points: square, cut: false });
    });

    it("should keep a stub out of a handle", () => {
      expect(Pen.toggleCorner([at(0, 0), at(30, 0), at(30, 100)], 1, 14)).toEqual({
        points: [at(0, 0), at(14, 0), at(30, 16), at(30, 100)],
        cut: true,
      });
    });

    it("should leave a corner with no room for a cut", () => {
      expect(Pen.toggleCorner([at(0, 0), at(18, 0), at(18, 100)], 1, 14)).toBeNull();
    });

    it("should cut a square corner of two 45° parts with a straight part", () => {
      const toggled = Pen.toggleCorner([at(0, 0), at(50, 50), at(100, 0)], 1, 14);
      expect(toggled?.cut).toBe(true);
      expect(toggled?.points[1].y).toBeCloseTo(toggled?.points[2].y ?? NaN);
    });

    it("should square a 45° step at the corner it toggles", () => {
      const step = [at(0, 0), at(50, 0), at(100, 50), at(150, 50)];
      expect(Pen.toggleCorner(step, 1, 14)?.points).toEqual([
        at(0, 0),
        at(50, 0),
        at(50, 50),
        at(150, 50),
      ]);
      expect(Pen.toggleCorner(step, 2, 14)?.points).toEqual([
        at(0, 0),
        at(100, 0),
        at(100, 50),
        at(150, 50),
      ]);
    });

    it("should leave the ends of a path alone", () => {
      expect(Pen.toggleCorner(square, 0, 14)).toBeNull();
      expect(Pen.toggleCorner(square, 3, 14)).toBeNull();
    });
  });

  describe("follow", () => {
    const OUT = at(1, 0);

    it("should keep a path whose first corner lines up with its handle", () => {
      const bends = [at(50, 0), at(50, 100)];
      expect(Pen.follow(at(0, 0), OUT, bends, at(100, 100), 14)).toBe(bends);
    });

    it("should slide the first part with a handle that moves across it", () => {
      expect(
        Pen.follow(at(0, 20), OUT, [at(50, 0), at(50, 100)], at(100, 100), 14),
      ).toEqual([at(50, 20), at(50, 100)]);
    });

    it("should keep a 45° part at 45° as its handle moves", () => {
      expect(
        Pen.follow(at(0, 10), OUT, [at(20, 0), at(60, 40), at(60, 100)], at(0, 0), 14),
      ).toEqual([at(20, 10), at(60, 50), at(60, 100)]);
    });

    it("should keep the first part at least a stub long", () => {
      expect(Pen.follow(at(40, 10), OUT, [at(50, 0)], at(50, 50), 14)).toEqual([
        at(54, 10),
      ]);
    });

    it("should give up when a part would turn back", () => {
      expect(
        Pen.follow(at(0, 120), OUT, [at(50, 0), at(50, 100)], at(100, 100), 14),
      ).toBeNull();
    });
  });

  describe("snap", () => {
    const targets = Pen.targetsOf({
      points: [at(50, 50)],
      parts: [],
      width: 2,
      gap: 6,
    });

    it("should guide from the point the cursor lines up with", () => {
      expect(Pen.snap(at(53, 120), targets, 8)).toEqual({
        at: at(50, 120),
        guides: [{ from: at(50, 50), to: at(50, 120), gap: false }],
      });
    });

    it("should draw no guide for a snap onto the point itself", () => {
      expect(Pen.snap(at(53, 47), targets, 8)).toEqual({ at: at(50, 50), guides: [] });
    });

    describe("gaps", () => {
      const beside = (a: xy.XY, b: xy.XY): Pen.Targets =>
        Pen.targetsOf({ points: [], parts: [{ a, b, width: 10 }], width: 2, gap: 6 });

      it("should keep the gap on each side of a vertical part, past its ends", () => {
        expect(beside(at(100, 0), at(100, 200)).x).toEqual([
          { at: 88, from: at(100, 0), gap: true, lo: -40, hi: 240 },
          { at: 112, from: at(100, 0), gap: true, lo: -40, hi: 240 },
        ]);
      });

      it("should guide across the gap from a horizontal part", () => {
        expect(Pen.snap(at(100, 90), beside(at(0, 100), at(200, 100)), 8)).toEqual({
          at: at(100, 88),
          guides: [{ from: at(100, 100), to: at(100, 88), gap: true }],
        });
      });

      it("should not snap to a gap past the reach of its part", () => {
        expect(Pen.snap(at(300, 90), beside(at(0, 100), at(200, 100)), 8)).toEqual({
          at: at(300, 90),
          guides: [],
        });
      });

      it("should keep no gap from a slanted part", () => {
        expect(beside(at(0, 0), at(100, 100))).toEqual({ x: [], y: [] });
      });
    });
  });

  describe("flip", () => {
    it("should turn one posture into the other", () => {
      expect(Pen.flip("x")).toBe("y");
      expect(Pen.flip("y")).toBe("x");
    });
  });

  describe("heading", () => {
    it("should step -1, 0, or 1 on each axis", () => {
      expect(Pen.heading(at(0, 0), at(30, -5))).toEqual(at(1, -1));
      expect(Pen.heading(at(10, 10), at(10.001, 40))).toEqual(at(0, 1));
    });
  });

  describe("through", () => {
    const bx = box.construct({ x: 0, y: 0 }, { width: 40, height: 40 });

    it("should report a part that runs across the inside of a box", () => {
      expect(Pen.through(at(-10, 20), at(50, 20), bx)).toBe(true);
    });

    it("should report a part that only grazes the edge of a box as outside", () => {
      expect(Pen.through(at(-10, 1), at(50, 1), bx)).toBe(false);
    });

    it("should report a part that stops short of a box as outside", () => {
      expect(Pen.through(at(-30, 20), at(-5, 20), bx)).toBe(false);
    });
  });

  describe("carry", () => {
    const edge = (key: string, bends: xy.XY[]): Pen.Carried => ({
      key,
      source: { node: "a" },
      target: { node: "b" },
      config: { bends },
    });

    it("should move the corners of a path whose two ends move together", () => {
      const deltas = new Map([
        ["a", at(10, 5)],
        ["b", at(10, 5)],
      ]);
      expect(Pen.carry([edge("e", [at(0, 0), at(20, 0)])], deltas)).toEqual([
        { key: "e", bends: [at(10, 5), at(30, 5)] },
      ]);
    });

    it("should keep the corners when only one end moves", () => {
      const deltas = new Map([["a", at(10, 5)]]);
      expect(Pen.carry([edge("e", [at(0, 0)])], deltas)).toEqual([]);
    });

    it("should leave a path with no corners alone", () => {
      const deltas = new Map([
        ["a", at(10, 5)],
        ["b", at(10, 5)],
      ]);
      expect(Pen.carry([edge("e", [])], deltas)).toEqual([]);
    });
  });
});

describe("straighten", () => {
  const OPTIONS: Pen.StraightenOptions = { reach: 12, stub: 14 };

  it("should slide the part after a step onto the part at the handle", () => {
    expect(
      Pen.straighten(
        [at(0, 0), at(100, 0), at(100, 4), at(200, 4), at(200, 90)],
        OPTIONS,
      ),
    ).toEqual([at(0, 0), at(200, 0), at(200, 90)]);
  });

  it("should slide the part before a step onto the part at the handle", () => {
    expect(
      Pen.straighten(
        [at(0, 90), at(0, 4), at(100, 4), at(100, 0), at(200, 0)],
        OPTIONS,
      ),
    ).toEqual([at(0, 90), at(0, 0), at(200, 0)]);
  });

  it("should slide the shorter part when no part is at a handle", () => {
    expect(
      Pen.straighten(
        [at(0, 90), at(0, 0), at(50, 0), at(50, 6), at(200, 6), at(200, 90)],
        OPTIONS,
      ),
    ).toEqual([at(0, 90), at(0, 6), at(200, 6), at(200, 90)]);
  });

  it("should remove a step aside and back", () => {
    expect(
      Pen.straighten(
        [at(0, 0), at(80, 0), at(80, -10), at(120, -10), at(120, 0), at(200, 0)],
        OPTIONS,
      ),
    ).toEqual([at(0, 0), at(200, 0)]);
  });

  it("should remove a 45° step", () => {
    expect(
      Pen.straighten(
        [at(0, 0), at(80, 0), at(88, 8), at(200, 8), at(200, 90)],
        OPTIONS,
      ),
    ).toEqual([at(0, 0), at(200, 0), at(200, 90)]);
  });

  it("should remove a step too small to see", () => {
    expect(
      Pen.straighten(
        [at(0, 0), at(0, 60), at(0.0625, 60), at(0.0625, 142), at(217, 142)],
        { reach: 1, stub: 14 },
      ),
    ).toEqual([at(0, 0), at(0, 142), at(217, 142)]);
  });

  it("should keep a step between two handles", () => {
    const step = [at(0, 0), at(100, 0), at(100, 4), at(200, 4)];
    expect(Pen.straighten(step, OPTIONS)).toEqual(step);
  });

  it("should keep a step wider than the reach", () => {
    const step = [at(0, 0), at(100, 0), at(100, 13), at(200, 13), at(200, 90)];
    expect(Pen.straighten(step, OPTIONS)).toEqual(step);
  });

  it("should keep a turn back the other way", () => {
    const turn = [at(0, 0), at(100, 0), at(100, 10), at(0, 10), at(0, 90)];
    expect(Pen.straighten(turn, OPTIONS)).toEqual(turn);
  });

  it("should keep a step whose removal would run a part back over itself", () => {
    const hook = [at(0, 0), at(100, 0), at(100, 8), at(200, 8), at(200, 0), at(150, 0)];
    expect(Pen.straighten(hook, OPTIONS)).toEqual(hook);
  });

  it("should keep a step whose removal would leave no stub at a handle", () => {
    const short = [at(0, 0), at(100, 0), at(100, 10), at(200, 10), at(200, -10)];
    expect(Pen.straighten(short, OPTIONS)).toEqual(short);
  });

  it("should keep a step that the path may not lose", () => {
    const step = [at(0, 0), at(100, 0), at(100, 4), at(200, 4), at(200, 90)];
    expect(Pen.straighten(step, { ...OPTIONS, accept: () => false })).toEqual(step);
  });
});
