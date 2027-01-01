// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Route } from "@/schematic/edge/common/route";

const SIZE = { width: 40, height: 40 };

const request = (key: string, y: number, toY = y): Route.Request => ({
  key,
  source: { position: { x: 40, y: y + 20 }, orientation: "right" },
  target: { position: { x: 400, y: toY + 20 }, orientation: "left" },
  sourceBox: box.construct({ x: 0, y }, SIZE),
  targetBox: box.construct({ x: 400, y: toY }, SIZE),
});

const corners = (points: xy.XY[]): number => points.length - 2;

describe("Route.route", () => {
  it("should run straight between facing handles", () => {
    expect(
      Route.route({ requests: [request("a", 0)], obstacles: [] }).get("a"),
    ).toEqual([
      { x: 38, y: 20 },
      { x: 402, y: 20 },
    ]);
  });

  describe("close facing ports", () => {
    const regulator: Route.Request = {
      key: "pipe",
      sourceBox: box.construct({ x: 501, y: 132 }, { width: 59, height: 97 }),
      targetBox: box.construct({ x: 501, y: 187 }, { width: 38, height: 38 }),
      source: { position: { x: 519.98, y: 185 }, orientation: "bottom" },
      target: { position: { x: 520, y: 205 }, orientation: "top" },
      width: 10,
    };

    it.each([false, true])(
      "should join facing valves inside overlapping frames (reversed %s)",
      (reverse) => {
        const { source, target, sourceBox, targetBox } = regulator;
        const req = reverse
          ? {
              ...regulator,
              source: target,
              target: source,
              sourceBox: targetBox,
              targetBox: sourceBox,
            }
          : regulator;
        const points = Route.route({
          requests: [req],
          obstacles: [
            { key: "regulator", box: sourceBox },
            { key: "check", box: targetBox },
            {
              key: "drawing",
              box: box.construct({ x: 495, y: 133 }, { width: 68, height: 70 }),
              body: sourceBox,
            },
          ],
        }).get(req.key);
        const direct = [
          { x: 519.98, y: 183 },
          { x: 520, y: 207 },
        ];
        expect(points).toEqual(reverse ? direct.reverse() : direct);
      },
    );
    const horizontal: Route.Request = {
      key: "pipe",
      sourceBox: box.construct({ x: 132, y: 501 }, { width: 97, height: 59 }),
      targetBox: box.construct({ x: 187, y: 501 }, { width: 38, height: 38 }),
      source: { position: { x: 185, y: 520 }, orientation: "right" },
      target: { position: { x: 205, y: 520 }, orientation: "left" },
      width: 10,
    };

    it("should reconsider a short horizontal join when an obstacle moves across it", () => {
      const cache = Route.createCache();
      const route = (y: number) =>
        Route.route({
          cache,
          requests: [horizontal],
          obstacles: [
            { key: "regulator", box: horizontal.sourceBox },
            { key: "check", box: horizontal.targetBox },
            {
              key: "block",
              box: box.construct({ x: 194, y }, { width: 2, height: 18 }),
            },
          ],
        }).get(horizontal.key)!;
      const direct = [
        { x: 183, y: 520 },
        { x: 207, y: 520 },
      ];
      expect(route(600)).toEqual(direct);
      expect(corners(route(511))).toBeGreaterThan(0);
      expect(route(600)).toEqual(direct);
    });

    it.each([
      ["crossed", 175, 520],
      ["offset", 205, 525],
    ] as const)("should keep the bends between %s ports", (_, x, y) => {
      const req: Route.Request = {
        ...horizontal,
        target: { ...horizontal.target, position: { x, y } },
        targetBox: box.construct({ x: x - 18, y: 501 }, { width: 38, height: 38 }),
      };
      const points = Route.route({
        requests: [req],
        obstacles: [
          { key: "regulator", box: req.sourceBox },
          { key: "check", box: req.targetBox },
        ],
      }).get(req.key)!;
      expect(corners(points)).toBeGreaterThan(0);
    });
  });

  describe("centered ends", () => {
    const TEE = box.construct({ x: 184, y: 84 }, { width: 32, height: 32 });
    const VALVE = box.construct({ x: 140, y: 200 }, SIZE);
    const branch = (orientation: "bottom" | "left"): Route.Request => ({
      key: "a",
      source: { position: { x: 200, y: 116 }, orientation },
      target: { position: { x: 160, y: 200 }, orientation: "top" },
      sourceBox: TEE,
      targetBox: VALVE,
      sourceCentered: true,
    });

    it("should leave the center out of the side the end joins", () => {
      const points = Route.route({ requests: [branch("bottom")], obstacles: [] }).get(
        "a",
      )!;
      expect(points[0]).toEqual({ x: 200, y: 100 });
      expect(points[1].x).toBe(200);
      expect(points[1].y).toBeGreaterThanOrEqual(100 + Route.DEFAULT_OPTIONS.stub);
    });

    it("should never leave the center back across its side", () => {
      const points = Route.route({ requests: [branch("left")], obstacles: [] }).get(
        "a",
      )!;
      expect(points[1].y).toBe(100);
      expect(points[1].x).toBeLessThan(200);
    });

    it("should step aside to line up with a far end close by", () => {
      const req: Route.Request = {
        key: "a",
        source: { position: { x: 400, y: 108 }, orientation: "left" },
        target: { position: { x: 216, y: 100 }, orientation: "right" },
        sourceBox: box.construct({ x: 400, y: 88 }, SIZE),
        targetBox: TEE,
        targetCentered: true,
      };
      const points = Route.route({ requests: [req], obstacles: [] }).get("a")!;
      expect(points.at(-1)).toEqual({ x: 200, y: 100 });
      expect(points.at(-2)).toEqual({ x: 200, y: 108 });
      expect(corners(points)).toBe(1);
    });

    it.each([0.0125, 0.5])(
      "should end a straight pipe at a junction offset by %d on the grid",
      (offset) => {
        const x = 200 - offset;
        const req: Route.Request = {
          key: "pipe",
          source: { position: { x, y: 40 }, orientation: "bottom" },
          target: { position: { x: 200, y: 116 }, orientation: "bottom" },
          sourceBox: box.construct({ x: x - 20, y: 0 }, SIZE),
          targetBox: TEE,
          targetCentered: true,
          width: 20,
        };
        const points = Route.route({ requests: [req], obstacles: [] }).get(req.key);
        expect(points).toEqual([
          { x, y: 40 - Route.TUCK },
          { x: 200, y: 100 },
        ]);
      },
    );

    it("should leave the center on its own line when a lane runs just beside it", () => {
      // The line placed at x = 215.68 opens a lane 16 to its left, 0.32 from the
      // center.
      const placed: Route.Request = {
        key: "b",
        source: { position: { x: 215.68, y: 300 }, orientation: "left" },
        target: { position: { x: 215.68, y: 330 }, orientation: "top" },
        sourceBox: box.construct({ x: 215.68, y: 300 }, { width: 0, height: 0 }),
        targetBox: box.construct({ x: 198, y: 330 }, SIZE),
        sourceFree: true,
        width: 10,
      };
      const up: Route.Request = {
        key: "a",
        source: { position: { x: 200, y: 84 }, orientation: "top" },
        target: { position: { x: 215.68, y: -100 }, orientation: "bottom" },
        sourceBox: TEE,
        targetBox: box.construct({ x: 196, y: -140 }, SIZE),
        sourceCentered: true,
        width: 10,
      };
      const points = Route.route({ requests: [placed, up], obstacles: [] }).get("a")!;
      expect(points[0]).toEqual({ x: 200, y: 100 });
      expect(points[1].x).toBe(200);
    });
  });

  it("should leave a handle straight for at least the stub length", () => {
    const points = Route.route({ requests: [request("a", 0, 200)], obstacles: [] }).get(
      "a",
    )!;
    expect(points[1].x - points[0].x).toBeGreaterThanOrEqual(
      Route.DEFAULT_OPTIONS.stub,
    );
  });

  describe("a handle that faces into its own symbol", () => {
    // An agitator's mount sits at the top of its box and its neck leaves down through
    // the box, into a nozzle just below.
    const AGITATOR = box.construct({ x: 65, y: 100 }, { width: 70, height: 70 });
    const neck = (gap: number): Route.Request => ({
      key: "a",
      source: { position: { x: 100, y: 101 }, orientation: "bottom" },
      target: { position: { x: 100, y: 101 + gap }, orientation: "top" },
      sourceBox: AGITATOR,
      targetBox: box.construct({ x: 30, y: 100 + gap }, { width: 140, height: 180 }),
    });

    it.each([0, 1, 6, 12])(
      "should leave it by the stub alone and run straight to a port %d px ahead",
      (gap) => {
        const points = Route.route({
          requests: [neck(gap)],
          obstacles: [{ key: "agitator", box: AGITATOR }],
        }).get("a");
        expect(points).toEqual([
          { x: 100, y: 101 - Route.TUCK },
          { x: 100, y: 101 + gap + Route.TUCK },
        ]);
      },
    );

    it("should clear its own symbol from a handle inside it that faces past its middle", () => {
      // An angled valve's actuator port sits just left of the middle of its box and
      // faces right, and its line ends below and to the left of the valve.
      const VALVE = box.construct({ x: 100, y: 100 }, { width: 65.5, height: 92 });
      const points = Route.route({
        requests: [
          {
            key: "a",
            source: { position: { x: 130.8, y: 131.6 }, orientation: "right" },
            target: { position: { x: 60, y: 320 }, orientation: "top" },
            sourceBox: VALVE,
            targetBox: box.construct({ x: 60, y: 320 }, { width: 0, height: 0 }),
          },
        ],
        obstacles: [{ key: "valve", box: VALVE }],
      }).get("a")!;
      expect(points[1].x).toBeGreaterThan(box.right(VALVE));
      expect(points[1].y).toBe(131.6);
    });

    it("should still clear its own symbol from a handle on the face it points at", () => {
      const points = Route.route({
        requests: [request("a", 0, 200)],
        obstacles: [],
      }).get("a")!;
      expect(points[1].x - points[0].x).toBeGreaterThanOrEqual(
        Route.DEFAULT_OPTIONS.margin,
      );
    });
  });

  it("should take the path with fewer corners over a slightly shorter one", () => {
    const points = Route.route({ requests: [request("a", 0, 200)], obstacles: [] }).get(
      "a",
    )!;
    expect(corners(points)).toBe(2);
  });

  describe("centering", () => {
    const jog = (points: xy.XY[]): number => points[1].x;

    it("should put the corners of a step midway between its symbols", () => {
      const points = Route.route({
        requests: [request("a", 0, 200)],
        obstacles: [],
      }).get("a")!;
      expect(corners(points)).toBe(2);
      expect(jog(points)).toBe(220);
    });

    it("should center a step in the space a symbol beside it leaves", () => {
      const wall = box.construct({ x: 100, y: 60 }, { width: 40, height: 100 });
      const points = Route.route({
        requests: [request("a", 0, 200)],
        obstacles: [{ key: "w", box: wall }],
      }).get("a")!;
      const { margin, stub } = Route.DEFAULT_OPTIONS;
      expect(jog(points)).toBe((box.right(wall) + margin + 400 - stub) / 2);
    });

    it("should line up the steps of lines in one space a gap apart", () => {
      const paths = Route.route({
        requests: [request("a", 0, 200), request("b", 60, 260)],
        obstacles: [],
      });
      const { gap } = Route.DEFAULT_OPTIONS;
      expect(jog(paths.get("a")!)).toBe(220);
      expect(jog(paths.get("b")!)).toBe(220 - 2 - gap);
    });
  });

  it("should keep the margin clear around an obstacle", () => {
    const wall = box.construct({ x: 200, y: -40 }, { width: 40, height: 120 });
    const points = Route.route({
      requests: [request("a", 0)],
      obstacles: [{ key: "w", box: wall }],
    }).get("a")!;
    const { margin } = Route.DEFAULT_OPTIONS;
    const clear = points.every(
      (p) =>
        p.x <= box.left(wall) - margin ||
        p.x >= box.right(wall) + margin ||
        p.y <= box.top(wall) - margin ||
        p.y >= box.bottom(wall) + margin,
    );
    expect(clear).toBe(true);
  });

  it("should keep clear of a symbol far off when a tall one sends it around", () => {
    const a = request("a", 0);
    const tall = box.construct({ x: 200, y: -400 }, { width: 40, height: 1200 });
    const above = box.construct({ x: 100, y: -440 }, { width: 240, height: 20 });
    const points = Route.route({
      requests: [a],
      obstacles: [
        { key: "source", box: a.sourceBox },
        { key: "target", box: a.targetBox },
        { key: "tall", box: tall },
        { key: "above", box: above },
      ],
    }).get("a")!;
    const { margin } = Route.DEFAULT_OPTIONS;
    const crosses = points.slice(1).some((q, i) => {
      const p = points[i];
      return (
        Math.max(p.x, q.x) > box.left(above) - margin &&
        Math.min(p.x, q.x) < box.right(above) + margin &&
        Math.max(p.y, q.y) > box.top(above) - margin &&
        Math.min(p.y, q.y) < box.bottom(above) + margin
      );
    });
    expect(crosses).toBe(false);
  });

  it("should keep lines that run side by side a gap apart", () => {
    const paths = Route.route({
      requests: [request("a", 0, 200), request("b", 0, 260)],
      obstacles: [],
    });
    const drop = (points: xy.XY[]): number => points[1].x;
    const { gap } = Route.DEFAULT_OPTIONS;
    expect(
      Math.abs(drop(paths.get("a")!) - drop(paths.get("b")!)),
    ).toBeGreaterThanOrEqual(2 + gap);
  });

  it("should cross a placed line when going around costs more", () => {
    const across: Route.Request = {
      key: "across",
      source: { position: { x: 220, y: -100 }, orientation: "bottom" },
      target: { position: { x: 220, y: 140 }, orientation: "top" },
      sourceBox: box.construct({ x: 200, y: -140 }, SIZE),
      targetBox: box.construct({ x: 200, y: 140 }, SIZE),
    };
    const short = { ...request("a", 0), key: "a" };
    const paths = Route.route({ requests: [short, across], obstacles: [] });
    expect(paths.get("a")).toHaveLength(2);
    expect(paths.get("across")).toHaveLength(2);
  });

  it("should keep routed lines clear of a fixed line", () => {
    const fixed: Route.Fixed = {
      key: "f",
      points: [
        { x: 0, y: 120 },
        { x: 500, y: 120 },
      ],
      width: 10,
    };
    const points = Route.route({
      requests: [request("a", 0, 200)],
      obstacles: [],
      fixed: [fixed],
    }).get("a")!;
    const crossings = points.filter(
      (p, i) => i > 0 && (points[i - 1].y - 120) * (p.y - 120) < 0,
    );
    expect(crossings).toHaveLength(1);
    const runs = points.slice(1).filter((p, i) => Math.abs(p.y - points[i].y) < 0.01);
    for (const p of runs)
      expect(Math.abs(p.y - 120)).toBeGreaterThanOrEqual(
        (2 + 10) / 2 + Route.DEFAULT_OPTIONS.gap,
      );
  });

  it("should run alongside a line when no clear way exists", () => {
    const fixed: Route.Fixed = {
      key: "f",
      points: [
        { x: 100, y: 20 },
        { x: 300, y: 20 },
      ],
      width: 10,
    };
    const wall = (key: string, y: number): Route.Obstacle => ({
      key,
      box: box.construct({ x: 60, y }, { width: 280, height: 2000 }),
    });
    const points = Route.route({
      requests: [request("a", 0)],
      obstacles: [wall("above", -2000), wall("below", 40)],
      fixed: [fixed],
    }).get("a");
    expect(points).toEqual([
      { x: 38, y: 20 },
      { x: 402, y: 20 },
    ]);
  });

  it("should keep clear of a line that runs on into a shared symbol", () => {
    const fixed: Route.Fixed = {
      key: "f",
      points: [
        { x: 100, y: 26 },
        { x: 410, y: 26 },
      ],
      width: 10,
    };
    const points = Route.route({
      requests: [request("a", 0)],
      obstacles: [],
      fixed: [fixed],
    }).get("a")!;
    const runs = points
      .slice(1)
      .map((q, i) => [points[i], q])
      .filter(
        ([p, q]) => p.y === q.y && Math.max(p.x, q.x) > 120 && Math.min(p.x, q.x) < 340,
      );
    expect(runs).not.toHaveLength(0);
    for (const [p] of runs) expect(Math.abs(p.y - 26)).toBeGreaterThanOrEqual(12);
  });

  describe("with a cache", () => {
    const wall = (x: number, y = -40): Route.Obstacle => ({
      key: "w",
      box: box.construct({ x, y }, { width: 40, height: 120 }),
    });
    const beside = (y: number, width = 10): Route.Fixed => ({
      key: "f",
      points: [
        { x: 100, y },
        { x: 300, y },
      ],
      width,
    });
    const move = (points: xy.XY[], by: xy.XY): xy.XY[] =>
      points.map((p) => xy.translate(p, by));

    type Pass = Omit<Route.Params, "cache">;

    /** createPasses returns a function that routes pass after pass on one cache. */
    const createPasses = () => {
      const cache = Route.createCache();
      return {
        cache,
        pass: (params: Pass) => Route.route({ ...params, cache }),
      };
    };

    const LINE = [request("a", 0)];

    it.each<[string, Partial<Pass>, Partial<Pass>]>([
      ["a fixed line moves onto it", { fixed: [beside(400)] }, { fixed: [beside(20)] }],
      [
        "a fixed line beside it widens",
        { fixed: [beside(32, 2)] },
        { fixed: [beside(32, 30)] },
      ],
      [
        "a fixed line beside it narrows",
        { fixed: [beside(32, 30)] },
        { fixed: [beside(32, 2)] },
      ],
      ["an obstacle moves onto it", { obstacles: [] }, { obstacles: [wall(200)] }],
      [
        "the obstacle it went around moves off",
        { obstacles: [wall(200)] },
        { obstacles: [wall(900)] },
      ],
    ])("should re-route a path when %s", (_, before, after) => {
      const { pass } = createPasses();
      const params = { requests: LINE, obstacles: [] };
      const first = pass({ ...params, ...before }).get("a");
      const next = pass({ ...params, ...after }).get("a");
      expect(next).not.toEqual(first);
      expect(next).toEqual(Route.route({ ...params, ...after }).get("a"));
    });

    it("should keep a path while its ends and the obstacles stay put", () => {
      const { pass } = createPasses();
      const requests = [request("a", 0, 200)];
      const first = pass({ requests, obstacles: [] }).get("a");
      const second = pass({ requests, obstacles: [wall(900, 900)] }).get("a");
      expect(second).toBe(first);
    });

    it.each([
      {
        name: "an obstacle",
        at: (y: number) => ({ obstacles: [wall(200, y)] }),
      },
      {
        name: "a fixed line",
        at: (y: number) => ({ obstacles: [], fixed: [beside(y)] }),
      },
    ])("should leave $name that creeps onto a path", ({ at }) => {
      const { pass } = createPasses();
      let points: xy.XY[] | undefined;
      for (let y = 60; y >= 20; y -= 0.5)
        points = pass({ requests: LINE, ...at(y) }).get("a");
      const fresh = Route.route({ requests: LINE, ...at(20) }).get("a")!;
      expect(fresh.length).toBeGreaterThan(2);
      expect(points).toHaveLength(fresh.length);
      for (const [i, p] of points!.entries())
        expect(xy.equals(p, fresh[i], 1)).toBe(true);
    });

    it("should owe a kept line a pass when a line beside it moves off", () => {
      const { pass, cache } = createPasses();
      const requests = [request("a", 0), request("b", 14)];
      pass({ requests, obstacles: [] });
      const above = {
        key: "w",
        box: box.construct({ x: 200, y: -60 }, { width: 40, height: 70 }),
      };
      pass({ requests, obstacles: [above] });
      expect(Route.owes(cache)).toBe(true);
    });

    describe("and a budget", () => {
      it("should keep a line that might improve when its search passes it", () => {
        const { pass, cache } = createPasses();
        const around = pass({ requests: LINE, obstacles: [wall(200)] }).get("a");
        const off = { requests: LINE, obstacles: [wall(900)] };
        for (let i = 0; i < 2; i++) {
          expect(pass({ ...off, budget: 1 }).get("a")).toEqual(around);
          expect(Route.owes(cache)).toBe(true);
        }
        expect(pass(off).get("a")).toHaveLength(2);
        expect(Route.owes(cache)).toBe(false);
      });

      it("should route a line that might improve when its search fits it", () => {
        const { pass, cache } = createPasses();
        pass({ requests: LINE, obstacles: [wall(200)] });
        const off = { requests: LINE, obstacles: [wall(900)], budget: 100_000 };
        expect(pass(off).get("a")).toHaveLength(2);
        expect(Route.owes(cache)).toBe(false);
      });

      it("should keep a routed line clear of a line it keeps", () => {
        const { pass } = createPasses();
        const y = request("y", 0);
        const around = pass({ requests: [y], obstacles: [wall(200)] }).get("y")!;
        const short: Route.Request = {
          key: "x",
          source: { position: { x: 180, y: -52 }, orientation: "right" },
          target: { position: { x: 260, y: -52 }, orientation: "left" },
          sourceBox: box.construct({ x: 140, y: -72 }, SIZE),
          targetBox: box.construct({ x: 260, y: -72 }, SIZE),
        };
        const obstacles = [wall(900)];
        const paths = pass({ requests: [y, short], obstacles, budget: 1 });
        expect(paths.get("y")).toEqual(around);
        const fixed = [{ key: "y", points: around, width: 2 }];
        expect(paths.get("x")).toEqual(
          Route.route({ requests: [short], obstacles, fixed }).get("x"),
        );
      });

      it("should route a line past it when one of its ends moved", () => {
        const { pass, cache } = createPasses();
        pass({ requests: LINE, obstacles: [] });
        const moved = { requests: [request("a", 0, 100)], obstacles: [] };
        expect(pass({ ...moved, budget: 0 })).toEqual(Route.route(moved));
        expect(Route.owes(cache)).toBe(false);
      });
    });

    describe("when both ends of a line move as one", () => {
      it("should carry the path and search for nothing when all around it moves too", () => {
        const { pass, cache } = createPasses();
        const at = (y: number): Pass => ({
          requests: [request("a", y), request("b", y + 200, y + 300)],
          obstacles: [wall(200, y - 40)],
          fixed: [beside(y + 150)],
        });
        const before = pass(at(0));
        const after = pass({ ...at(17.3), budget: 0 });
        for (const key of ["a", "b"])
          expect(after.get(key)).toEqual(move(before.get(key)!, { x: 0, y: 17.3 }));
        expect(Route.owes(cache)).toBe(false);
      });

      it("should carry the path past what stands still, then find the best one", () => {
        const { pass, cache } = createPasses();
        const obstacles = [wall(200)];
        const around = pass({ requests: LINE, obstacles }).get("a")!;
        const up = { requests: [request("a", -30)], obstacles };
        const carried = pass({ ...up, budget: 0 }).get("a");
        expect(carried).toEqual(move(around, { x: 0, y: -30 }));
        expect(Route.owes(cache)).toBe(true);
        const best = pass(up).get("a");
        expect(best).not.toEqual(carried);
        expect(best).toEqual(Route.route(up).get("a"));
        expect(Route.owes(cache)).toBe(false);
      });

      it("should carry the path with its symbols in steps too small to count as a move", () => {
        const { pass, cache } = createPasses();
        const at = (y: number, x: number): Pass => {
          const line = request("a", y);
          return {
            requests: [line],
            obstacles: [{ key: "source", box: line.sourceBox }, wall(x)],
          };
        };
        const around = pass(at(0, 200)).get("a")!;
        // The wall is gone, so a search would find a straight path.
        for (let y = 0.5; y <= 3; y += 0.5) {
          const carried = pass({ ...at(y, 900), budget: 0 }).get("a");
          expect(carried).toEqual(move(around, { x: 0, y }));
          expect(Route.owes(cache)).toBe(true);
        }
      });

      it("should route at once when the carried path meets an obstacle", () => {
        const { pass } = createPasses();
        const obstacles = [wall(200, 100)];
        pass({ requests: LINE, obstacles });
        const onto = { requests: [request("a", 120)], obstacles };
        expect(pass({ ...onto, budget: 0 })).toEqual(Route.route(onto));
      });

      it("should leave a routed line that it lands on", () => {
        const { pass } = createPasses();
        const still = request("b", 300, 400);
        const before = pass({ requests: [request("a", 0, 100), still], obstacles: [] });
        const requests = [request("a", 290, 390), still];
        const after = pass({ requests, obstacles: [] });
        expect(after.get("b")).toEqual(before.get("b"));
        const fixed = [{ key: "b", points: before.get("b")!, width: 2 }];
        expect(after.get("a")).toEqual(
          Route.route({ requests: [requests[0]], obstacles: [], fixed }).get("a"),
        );
      });
    });

    it("should look for a path again only once something leaves", () => {
      const { pass, cache } = createPasses();
      const ring = [
        { x: 340, y: -60, width: 20, height: 160 },
        { x: 480, y: -60, width: 20, height: 160 },
        { x: 340, y: -80, width: 160, height: 20 },
        { x: 340, y: 100, width: 160, height: 20 },
      ].map(({ x, y, width, height }, i) => ({
        key: `ring${i}`,
        box: box.construct({ x, y }, { width, height }),
      }));
      const shut = { requests: LINE, obstacles: ring };
      expect(pass(shut).has("a")).toBe(false);
      const open = { requests: LINE, obstacles: ring.slice(1) };
      expect(pass({ ...open, budget: 0 }).has("a")).toBe(false);
      expect(Route.owes(cache)).toBe(true);
      expect(pass(open).get("a")).toHaveLength(2);
      expect(Route.owes(cache)).toBe(false);
    });

    it("should re-route a line that went around another line when that line goes", () => {
      const { pass } = createPasses();
      const across: Route.Request = {
        key: "across",
        source: { position: { x: 220, y: -100 }, orientation: "bottom" },
        target: { position: { x: 220, y: 140 }, orientation: "top" },
        sourceBox: box.construct({ x: 200, y: -140 }, SIZE),
        targetBox: box.construct({ x: 200, y: 140 }, SIZE),
      };
      const near = { requests: [request("near", 0, 10)], obstacles: [] };
      pass({ requests: [...near.requests, across], obstacles: [] });
      expect(pass(near)).toEqual(Route.route(near));
    });
  });
});

describe("Route.simplify", () => {
  it("should drop repeated points and points in the middle of a run", () => {
    expect(
      Route.simplify([
        { x: 0, y: 0 },
        { x: 0, y: 0 },
        { x: 10, y: 0 },
        { x: 20, y: 0 },
        { x: 20, y: 10 },
      ]),
    ).toEqual([
      { x: 0, y: 0 },
      { x: 20, y: 0 },
      { x: 20, y: 10 },
    ]);
  });
});
