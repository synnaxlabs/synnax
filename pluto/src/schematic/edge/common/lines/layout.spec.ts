// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { box, type location, type xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Lines } from "@/schematic/edge/common/lines";
import { Route } from "@/schematic/edge/common/route";
import { GroupBox } from "@/schematic/node/groupBox";

const SIZE = { width: 40, height: 40 };
const LOOK = { size: 10, weight: 400 };

const body = (
  key: string,
  at: xy.XY,
  routing: Lines.Body["routing"] = "around",
  size = SIZE,
): Lines.Body => ({ key, box: box.construct(at, size), routing, keepouts: [] });

const end = (node: string, x: number, y: number, orientation: location.Outer) => ({
  node,
  handle: { position: { x, y }, orientation },
});

const pipe = (
  key: string,
  source: Lines.End,
  target: Lines.End,
  overrides: Partial<Lines.Pipe> = {},
): Lines.Pipe => ({
  key,
  source,
  target,
  draw: "tube",
  bends: [],
  segments: [],
  strokeWidth: 2,
  width: Lines.tubeWidth(2),
  ...overrides,
});

const layout = (bodies: Lines.Body[], pipes: Lines.Pipe[]): Map<string, Lines.Line> =>
  new Map(
    Lines.layout({
      bodies: new Map(bodies.map((b) => [b.key, b])),
      pipes,
      cache: Route.createCache(),
    }).lines.map((l) => [l.key, l]),
  );

/** crosses reports whether a line of the given width enters a box. */
const crosses = (points: xy.XY[], b: box.Box, width = 0): boolean =>
  points.slice(1).some((q, i) => {
    const p = points[i];
    return (
      Math.max(p.x, q.x) + width / 2 > box.left(b) &&
      Math.min(p.x, q.x) - width / 2 < box.right(b) &&
      Math.max(p.y, q.y) + width / 2 > box.top(b) &&
      Math.min(p.y, q.y) - width / 2 < box.bottom(b)
    );
  });

const A = body("a", { x: 0, y: 0 });
const B = body("b", { x: 400, y: 0 });
const A_TO_B = pipe("ab", end("a", 40, 20, "right"), end("b", 400, 20, "left"));
const WALL = box.construct({ x: 200, y: -40 }, { width: 40, height: 120 });

describe("Lines.tubeWidth", () => {
  it.each([
    [1, 6],
    [2, 10],
    [3, 14],
    [4, 20],
    [5, 22],
    [6, 26],
  ])("should draw stroke width %i as a tube %i wide", (strokeWidth, width) => {
    expect(Lines.tubeWidth(strokeWidth)).toBe(width);
  });

  it("should widen a jacket with its tube", () => {
    expect(Lines.jacketWidth(4) - Lines.jacketWidth(3)).toBe(6);
  });
});

describe("Lines.layout", () => {
  it.each([-1, -0.3, 0.3, 1])(
    "should meet offset ports squarely at both ends for a shift of %f",
    (dy) => {
      const target = { ...end("b", 400, 20 + dy, "left"), fitting: "flanged" as const };
      const line = layout([A, B], [pipe("ab", A_TO_B.source, target)]).get("ab")!;
      expect(line.points).toHaveLength(2);
      expect(line.drawn?.map((p) => p.y)).toEqual([20, 20, 20 + dy, 20 + dy]);
      expect(line.fittings?.[1]?.origin?.y).toBe(20 + dy);
    },
  );

  it("should preserve a deliberate detour and the geometry of a signal", () => {
    const bends = [
      { x: 100, y: 20 },
      { x: 100, y: 80 },
      { x: 300, y: 80 },
      { x: 300, y: 21 },
    ];
    const target = end("b", 400, 21, "left");
    const laid = layout([A, B], [pipe("ab", A_TO_B.source, target, { bends })]);
    expect(laid.get("ab")?.points.slice(1, -1)).toEqual(bends);
    const signal = pipe("s", A_TO_B.source, target, { draw: {} });
    expect(layout([A, B], [signal]).get("s")?.drawn).toBeUndefined();
  });

  it("should give a line the fitting of the part at each of its ends", () => {
    const flanged = { ...end("a", 40, 20, "right"), fitting: "flanged" as const };
    const laid = layout([A, B], [pipe("ab", flanged, end("b", 400, 20, "left"))]);
    expect(laid.get("ab")?.fittings).toEqual([{ look: "flanged", at: 1 }, undefined]);
  });

  it("should start a fitting at the point its end gives, from where the line ends", () => {
    const welded = {
      ...end("a", 40, 20, "right"),
      fitting: "welded" as const,
      start: { x: 49, y: 20 },
    };
    const ab = layout([A, B], [pipe("ab", welded, end("b", 400, 20, "left"))]).get(
      "ab",
    )!;
    // The line runs on under the symbol's outline, so the look starts further in.
    expect(ab.points[0].y).toBe(20);
    expect(ab.fittings?.[0]).toEqual({ look: "welded", at: 49 - ab.points[0].x });
  });

  describe("pipe groups", () => {
    const MIDDLE = { x: 200, y: 0 };
    const WIRE = { draw: {}, wire: true } satisfies Partial<Lines.Pipe>;

    /** Lays out a line on each side of a middle symbol, and more from its bottom. */
    const groupsAt = (
      middle: Lines.Body,
      {
        left,
        right,
        below = [],
        down,
      }: {
        left?: Partial<Lines.Pipe>;
        right?: Partial<Lines.Pipe>;
        below?: string[];
        down?: Partial<Lines.Pipe>;
      } = {},
    ): (string | undefined)[] => {
      const lines = layout(
        [A, middle, B, body("d", { x: 200, y: 300 })],
        [
          pipe("left", A_TO_B.source, end("m", 200, 20, "left"), left),
          pipe("right", end("m", 240, 20, "right"), A_TO_B.target, right),
          ...below.map((key) =>
            pipe(key, end("m", 220, 40, "bottom"), end("d", 220, 300, "top"), down),
          ),
        ],
      );
      return ["left", "right", ...below].map((key) => lines.get(key)?.pipeGroup);
    };

    it.each<[string, Partial<Lines.Body>]>([
      ["a tee", { routing: "center" }],
      ["a part that sits on its pipe", { routing: "under" }],
      ["an inline symbol", { inline: true }],
    ])("should run a pipe on through %s", (_, middle) => {
      const [left, right] = groupsAt({ ...body("m", MIDDLE), ...middle });
      expect(left).toBeDefined();
      expect(right).toEqual(left);
    });

    it("should end a pipe at any other symbol", () => {
      const [left, right] = groupsAt(body("m", MIDDLE));
      expect(right).not.toEqual(left);
    });

    it("should run a pipe on through every arm of a tee", () => {
      const groups = groupsAt(body("m", MIDDLE, "center"), { below: ["down"] });
      expect(new Set(groups).size).toBe(1);
    });

    it("should end a pipe at an inline symbol where three lines meet", () => {
      const meter = { ...body("m", MIDDLE), inline: true };
      expect(new Set(groupsAt(meter, { below: ["down"] })).size).toBe(3);
    });

    it("should end a signal at an inline symbol", () => {
      const meter = { ...body("m", MIDDLE), inline: true };
      const [left, right] = groupsAt(meter, { left: WIRE, right: WIRE });
      expect(left).toBeDefined();
      expect(right).not.toEqual(left);
    });

    it("should keep a pipe whole while a person draws a line from its middle", () => {
      const meter = { ...body("m", MIDDLE), inline: true };
      const [left, right] = groupsAt(meter, {
        below: ["draft"],
        down: { unfinished: true },
      });
      expect(right).toEqual(left);
    });

    it("should join no pipes through a line that a person still draws", () => {
      const lines = layout(
        [A, body("m", MIDDLE, "center"), body("n", { x: 200, y: 200 }, "center"), B],
        [
          pipe("left", A_TO_B.source, end("m", 200, 20, "left")),
          pipe("right", end("n", 240, 220, "right"), A_TO_B.target),
          pipe("draft", end("m", 220, 40, "bottom"), end("n", 220, 200, "top"), {
            unfinished: true,
          }),
        ],
      );
      expect(lines.get("left")?.pipeGroup).toBeDefined();
      expect(lines.get("right")?.pipeGroup).not.toEqual(lines.get("left")?.pipeGroup);
    });

    it("should not join a tube to a signal", () => {
      const [left, right] = groupsAt(body("m", MIDDLE, "center"), { right: WIRE });
      expect(right).not.toEqual(left);
    });
  });

  it("should draw a straight line between two facing handles", () => {
    expect(layout([A, B], [A_TO_B]).get("ab")?.points).toEqual([
      { x: 38, y: 20 },
      { x: 402, y: 20 },
    ]);
  });

  it("should write a pipe's label above its line", () => {
    const labeled = { ...A_TO_B, label: { text: "N2", look: LOOK, positions: [] } };
    const ln = layout([A, B], [labeled]).get("ab")!;
    expect(ln.labels.map(({ text, at }) => ({ text, at }))).toEqual([
      { text: "N2", at: { x: 220, y: 8 } },
    ]);
    expect(ln.labelGroup).toEqual("ab");
  });

  it("should write no label for a pipe whose label text is blank", () => {
    const blank = { ...A_TO_B, label: { text: "  ", look: LOOK, positions: [] } };
    const ln = layout([A, B], [blank]).get("ab")!;
    expect(ln.labels).toEqual([]);
    expect(ln.labelGroup).toBeUndefined();
  });

  it("should write a label over a symbol that lines route through", () => {
    const frame = box.construct({ x: 120, y: -40 }, { width: 140, height: 120 });
    const group = { ...body("group", box.topLeft(frame), "through"), box: frame };
    const labeled = { ...A_TO_B, label: { text: "N2", look: LOOK, positions: [] } };
    const ln = layout([A, B, group], [labeled]).get("ab")!;
    expect(ln.labels.map(({ at }) => at)).toEqual([{ x: 220, y: 8 }]);
  });

  it("should route around a symbol between the two ends", () => {
    const wall = { ...body("wall", box.topLeft(WALL)), box: WALL };
    const { points } = layout([A, B, wall], [A_TO_B]).get("ab")!;
    expect(points.length).toBeGreaterThan(2);
    expect(crosses(points, WALL)).toBe(false);
  });

  it("should route around the parts of a symbol drawn outside its body", () => {
    const named = {
      ...body("c", { x: 500, y: 500 }),
      keepouts: [{ box: WALL, drawing: false }],
    };
    const { points } = layout([A, B, named], [A_TO_B]).get("ab")!;
    expect(crosses(points, WALL)).toBe(false);
  });

  it.each([
    {
      end: "source",
      other: body("b", { x: 68, y: 0 }),
      join: pipe("ab", end("a", 40, 20, "right"), end("b", 68, 20, "left")),
      part: box.construct({ x: 47, y: 12 }, { width: 14, height: 16 }),
    },
    {
      end: "target",
      other: body("b", { x: 0, y: 68 }),
      join: pipe("ab", end("b", 20, 68, "top"), end("a", 20, 40, "bottom")),
      part: box.construct({ x: 8, y: 47 }, { width: 24, height: 14 }),
    },
  ])(
    "should keep a short join clear when a name replaces the $end drawing",
    ({ other, join, part }) => {
      const cache = Route.createCache();
      const points = (drawing: boolean) => {
        const named = { ...A, keepouts: [{ box: part, drawing }] };
        return Lines.layout({
          bodies: new Map([named, other].map((b) => [b.key, b])),
          pipes: [join],
          cache,
        }).lines[0].points;
      };
      expect(points(true)).toHaveLength(2);
      expect(crosses(points(false), part, join.width)).toBe(false);
      expect(points(true)).toHaveLength(2);
    },
  );

  it("should pass through a symbol that lines route through", () => {
    const group = { ...body("group", box.topLeft(WALL), "through"), box: WALL };
    expect(layout([A, B, group], [A_TO_B]).get("ab")?.points).toHaveLength(2);
  });

  describe("drawn corners", () => {
    const LOW = body("b", { x: 400, y: 200 });
    const A_TO_LOW = pipe("ab", end("a", 40, 20, "right"), end("b", 400, 220, "left"));

    it("should keep the corners a person drew", () => {
      const drawn = {
        ...A_TO_LOW,
        bends: [
          { x: 200, y: 20 },
          { x: 200, y: 220 },
        ],
      };
      expect(layout([A, LOW], [drawn]).get("ab")?.points).toEqual([
        { x: 38, y: 20 },
        { x: 200, y: 20 },
        { x: 200, y: 220 },
        { x: 402, y: 220 },
      ]);
    });

    it("should draw a leg straight out of its handle past a symbol close beside it", () => {
      const beside = body("c", { x: 110, y: 60 }, "around", { width: 40, height: 40 });
      const up = pipe("ab", end("a", 100, 200, "top"), end("b", 400, 20, "left"), {
        bends: [{ x: 100, y: 20 }],
      });
      const line = layout([body("a", { x: 80, y: 200 }), B, beside], [up]).get("ab")!;
      expect(line.points).toEqual([
        { x: 100, y: 202 },
        { x: 100, y: 20 },
        { x: 402, y: 20 },
      ]);
      const down = pipe("ab", up.target, up.source, { bends: up.bends });
      expect(
        layout([body("a", { x: 80, y: 200 }), B, beside], [down]).get("ab")!.points,
      ).toEqual(line.points.toReversed());
    });

    it("should keep a leg straight out of its handle through a symbol on it", () => {
      const over = body("c", { x: 80, y: 60 }, "around", { width: 40, height: 40 });
      const up = pipe("ab", end("a", 100, 200, "top"), end("b", 400, 20, "left"), {
        bends: [{ x: 100, y: 20 }],
      });
      const { points } = layout([body("a", { x: 80, y: 200 }), B, over], [up]).get(
        "ab",
      )!;
      expect(points).toEqual([
        { x: 100, y: 202 },
        { x: 100, y: 20 },
        { x: 402, y: 20 },
      ]);
    });

    it("should route other lines clear of a leg straight out of its handle", () => {
      const up = pipe("ab", end("a", 100, 200, "top"), end("b", 400, 20, "left"), {
        bends: [{ x: 100, y: 20 }],
      });
      const c = body("c", { x: 106, y: 40 }, "around", { width: 40, height: 20 });
      const d = body("d", { x: 106, y: 170 }, "around", { width: 40, height: 20 });
      const near = pipe("cd", end("c", 108, 60, "bottom"), end("d", 108, 170, "top"));
      const { points } = layout(
        [body("a", { x: 80, y: 200 }), B, c, d],
        [up, near],
      ).get("cd")!;
      const { gap } = Route.DEFAULT_OPTIONS;
      expect(Math.max(...points.map((p) => p.x))).toBeGreaterThanOrEqual(
        100 + up.width + gap,
      );
    });

    it("should slide the first corner onto a handle that moved across it", () => {
      const drawn = {
        ...A_TO_LOW,
        bends: [
          { x: 200, y: 0 },
          { x: 200, y: 220 },
        ],
      };
      expect(layout([A, LOW], [drawn]).get("ab")?.points).toEqual([
        { x: 38, y: 20 },
        { x: 200, y: 20 },
        { x: 200, y: 220 },
        { x: 402, y: 220 },
      ]);
    });

    describe("a symbol moved past its corners", () => {
      const NOZZLE = body("n", { x: 100, y: 120 });
      // The valve's pipe drops from its bottom handle, turns 45°, and runs left into
      // the right side of the nozzle.
      const valveAt = (y: number) => ({
        valve: body("v", { x: 200, y }),
        pipe: pipe("vn", end("v", 220, y + 40, "bottom"), end("n", 140, 140, "right"), {
          bends: [
            { x: 220, y: 100 },
            { x: 180, y: 140 },
          ],
        }),
      });

      it("should leave out a corner its handle moved past", () => {
        const { valve, pipe: p } = valveAt(90);
        expect(layout([valve, NOZZLE], [p]).get("vn")?.points).toEqual([
          { x: 220, y: 128 },
          { x: 220, y: 140 },
          { x: 138, y: 140 },
        ]);
      });

      it("should route a pipe that no longer fits between its handles", () => {
        const { valve, pipe: p } = valveAt(110);
        const { points } = layout([valve, NOZZLE], [p]).get("vn")!;
        expect(points[1].y).toBeGreaterThan(points[0].y);
        expect(crosses(points, box.construct({ x: 204, y: 114 }, 32))).toBe(false);
      });
    });

    it("should route a pipe out of a tee through the port it joins", () => {
      const tee = body("j", { x: 184, y: 84 }, "center", { width: 32, height: 32 });
      const valve = body("c", { x: 300, y: 100 });
      const p = pipe("jc", end("j", 200, 116, "bottom"), end("c", 300, 120, "left"));
      const { points } = layout([tee, valve], [p]).get("jc")!;
      expect(points[0]).toEqual({ x: 200, y: 100 });
      expect(points[1].x).toBe(200);
      expect(points[1].y).toBeGreaterThan(100);
    });

    it("should keep the angle of a part out of a tee that moved alone", () => {
      // The tee was at (200, 100). Its pipe ran down to (200, 160), then right.
      const tee = body("j", { x: 214, y: 84 }, "center", { width: 32, height: 32 });
      const valve = body("c", { x: 400, y: 140 });
      const p = pipe("jc", end("j", 230, 116, "bottom"), end("c", 400, 160, "left"), {
        bends: [{ x: 200, y: 160 }],
      });
      expect(layout([tee, valve], [p]).get("jc")?.points).toEqual([
        { x: 230, y: 100 },
        { x: 230, y: 160 },
        { x: 402, y: 160 },
      ]);
    });

    describe("a tee moved past the corners of its pipes", () => {
      // The tee was at (200, 100). It moved down past the first corner of each pipe.
      const tee = body("j", { x: 184, y: 184 }, "center", { width: 32, height: 32 });
      const right = body("c", { x: 440, y: 140 });
      const left = body("d", { x: -40, y: 40 });
      const up = pipe("p1", end("j", 200, 216, "bottom"), end("c", 440, 160, "left"), {
        bends: [{ x: 200, y: 160 }],
      });
      const aside = pipe("p2", end("j", 216, 200, "right"), end("d", 0, 60, "right"), {
        bends: [
          { x: 190, y: 140 },
          { x: 100, y: 140 },
          { x: 100, y: 60 },
        ],
      });
      /** heading returns the side of the tee a line leaves toward. */
      const heading = (points: xy.XY[]): xy.XY => ({
        x: Math.sign(Math.round(points[1].x - points[0].x)),
        y: Math.sign(Math.round(points[1].y - points[0].y)),
      });

      it("should turn the end of a pipe toward its corner, not hook back", () => {
        const { points } = layout([tee, right], [up]).get("p1")!;
        expect(points[0]).toEqual({ x: 200, y: 200 });
        expect(points[1]).toEqual({ x: 200, y: 160 });
      });

      it("should turn two ends at one tee to different sides", () => {
        const lines = layout([tee, right, left], [up, aside]);
        expect(heading(lines.get("p1")!.points)).toEqual({ x: 0, y: -1 });
        expect(heading(lines.get("p2")!.points)).toEqual({ x: -1, y: 0 });
      });

      it("should turn the same ends whatever the order of the pipes", () => {
        const a = layout([tee, right, left], [up, aside]);
        const b = layout([tee, right, left], [aside, up]);
        expect(b.get("p1")!.points).toEqual(a.get("p1")!.points);
        expect(b.get("p2")!.points).toEqual(a.get("p2")!.points);
      });

      it("should never turn an end for a line being drawn from the tee", () => {
        // The line being drawn leaves the top port, the side p1 turns to.
        const free = body("free", { x: 300, y: 60 }, "free", { width: 0, height: 0 });
        const draft = pipe(
          Lines.DRAFT,
          end("j", 200, 184, "top"),
          end("free", 300, 60, "left"),
          {
            bends: [
              { x: 200, y: 60 },
              { x: 300, y: 60 },
            ],
            unfinished: true,
          },
        );
        const alone = layout([tee, right], [up]).get("p1")!.points;
        const drawing = layout([tee, right, free], [up, draft]).get("p1")!.points;
        expect(drawing).toEqual(alone);
      });

      it("should draw no line for a pipe a person draws again, but keep its sides", () => {
        const before = layout([tee, right, left], [up, aside]);
        const pulled = layout([tee, right, left], [{ ...up, replaced: true }, aside]);
        expect(pulled.has("p1")).toBe(false);
        expect(pulled.get("p2")!.points).toEqual(before.get("p2")!.points);
      });
    });

    it("should keep the corners of a pipe a person is still drawing", () => {
      const bends = [
        { x: 200, y: 0 },
        { x: 300, y: 0 },
        { x: 300, y: 220 },
      ];
      const settled = layout([A, LOW], [{ ...A_TO_LOW, bends }]).get("ab")!;
      expect(settled.points).not.toEqual(expect.arrayContaining(bends.slice(0, 2)));
      const drawn = { ...A_TO_LOW, bends, unfinished: true };
      const { points } = layout([A, LOW], [drawn]).get("ab")!;
      expect(points).toEqual(expect.arrayContaining(bends));
    });
  });

  it("should draw a dragged path as stored, even through a symbol", () => {
    const wall = { ...body("wall", box.topLeft(WALL)), box: WALL };
    const segments = [
      { direction: "y" as const, length: 0 },
      { direction: "x" as const, length: 300 },
    ];
    const { points } = layout([A, B, wall], [{ ...A_TO_B, segments }]).get("ab")!;
    expect(points).toEqual([
      { x: 38, y: 20 },
      { x: 402, y: 20 },
    ]);
    expect(crosses(points, WALL)).toBe(true);
  });

  it("should stretch the last runs of a dragged path to meet a moved target", () => {
    const segments = [
      { direction: "x" as const, length: 60 },
      { direction: "y" as const, length: -50 },
      { direction: "x" as const, length: 300 },
      { direction: "y" as const, length: 50 },
    ];
    const { points } = layout([A, B], [{ ...A_TO_B, segments }]).get("ab")!;
    expect(points).toEqual([
      { x: 38, y: 20 },
      { x: 110, y: 20 },
      { x: 110, y: -30 },
      { x: 390, y: -30 },
      { x: 390, y: 20 },
      { x: 402, y: 20 },
    ]);
  });

  it("should route a dragged path that would enter its target from behind", () => {
    const behind = [
      { direction: "x" as const, length: 400 },
      { direction: "y" as const, length: 100 },
      { direction: "x" as const, length: -10 },
    ];
    const B_FACING_DOWN = pipe(
      "ab",
      end("a", 40, 20, "right"),
      end("b", 420, 40, "bottom"),
    );
    const { points } = layout([A, B], [{ ...B_FACING_DOWN, segments: behind }]).get(
      "ab",
    )!;
    const n = points.length;
    expect(points[n - 2].y).toBeGreaterThan(points[n - 1].y);
    expect(points[n - 2].x).toBeCloseTo(points[n - 1].x);
  });

  it("should route lines clear of a dragged path", () => {
    const C = body("c", { x: 0, y: 200 });
    const D = body("d", { x: 400, y: 200 });
    const segments = [
      { direction: "x" as const, length: 50 },
      { direction: "y" as const, length: 205 },
      { direction: "x" as const, length: 200 },
      { direction: "y" as const, length: -205 },
      { direction: "x" as const, length: 90 },
    ];
    const lines = layout(
      [A, B, C, D],
      [
        { ...A_TO_B, segments },
        pipe("cd", end("c", 40, 220, "right"), end("d", 400, 220, "left")),
      ],
    );
    expect(lines.get("ab")!.points).toContainEqual({ x: 300, y: 225 });
    const routed = lines.get("cd")!.points;
    const clear = Lines.tubeWidth(2) + Route.DEFAULT_OPTIONS.gap;
    for (const [i, q] of routed.slice(1).entries()) {
      const p = routed[i];
      if (Math.abs(p.y - q.y) > 0.01) continue;
      if (Math.max(p.x, q.x) <= 100 - clear || Math.min(p.x, q.x) >= 300 + clear)
        continue;
      expect(Math.abs(p.y - 225)).toBeGreaterThanOrEqual(clear);
    }
  });

  it("should meet lines at the center of a junction as one straight tee", () => {
    const j = body("j", { x: 215, y: 15 }, "center", { width: 10, height: 10 });
    const below = body("c", { x: 200, y: 200 });
    const lines = layout(
      [A, B, j, below],
      [
        pipe("aj", end("a", 40, 20, "right"), end("j", 215, 20, "left")),
        pipe("jb", end("j", 225, 20, "right"), end("b", 400, 20, "left")),
        pipe("jc", end("j", 220, 25, "bottom"), end("c", 220, 200, "top")),
      ],
    );
    const aj = lines.get("aj")!.points;
    const jb = lines.get("jb")!.points;
    const jc = lines.get("jc")!.points;
    expect(aj.at(-1)).toEqual(jb[0]);
    expect(jc[0]).toEqual(jb[0]);
    expect(new Set([...aj, ...jb].map((p) => p.y))).toEqual(new Set([20]));
  });

  describe("a tank's nozzle", () => {
    // The tank draws its nozzle's neck out to a face 12 px out of the wall.
    const faced = {
      ...end("a", 40, 20, "right"),
      fitting: "welded" as const,
      start: { x: 52, y: 20 },
      face: { x: 52, y: 20 },
    };

    it("should draw the pipe from a tuck under the face, and keep its points at the handle", () => {
      const ab = layout([A, B], [pipe("ab", faced, end("b", 400, 20, "left"))]).get(
        "ab",
      )!;
      expect(ab.drawn?.[0]).toEqual({ x: 52 - Route.TUCK, y: 20 });
      expect(ab.drawn?.at(-1)).toEqual(ab.points.at(-1));
      // Tees, grips, and the look still read the line from its handle.
      expect(ab.points[0]).toEqual({ x: 38, y: 20 });
      expect(ab.fittings?.[0]).toEqual({ look: "welded", at: 14 });
    });

    it("should limit the overlap at a nozzle with a live level", () => {
      const wet = { ...faced, overlap: 0.5 };
      const ab = layout([A, B], [pipe("ab", wet, end("b", 400, 20, "left"))]).get(
        "ab",
      )!;
      expect(ab.drawn?.[0]).toEqual({ x: 51.5, y: 20 });
      expect(ab.fittings?.[0]).toEqual({ look: "welded", at: 14 });
      expect(ab.points[0]).toEqual({ x: 38, y: 20 });
    });

    it("should start the pipe at its handle where the end gives no face", () => {
      const start = { ...faced, face: undefined };
      const ab = layout([A, B], [pipe("ab", start, end("b", 400, 20, "left"))]).get(
        "ab",
      )!;
      expect(ab.drawn).toBeUndefined();
    });

    it("should keep the corner past a face that lies beyond the straight run", () => {
      const far = { ...faced, face: { x: 90, y: 20 } };
      const below = body("b", { x: 60, y: 120 });
      const ab = layout([A, below], [pipe("ab", far, end("b", 80, 120, "top"))]).get(
        "ab",
      )!;
      const [first, corner] = ab.points;
      const radius = Lines.cornerRadius(ab.width);
      const run = corner.x - first.x;
      // The corner keeps its curve, so the drawn end stops two radii short of it.
      expect(ab.drawn?.[0].x).toBeCloseTo(
        first.x + Math.max(0, run - 2 * Math.min(radius, run / 2)),
      );
      expect(ab.drawn?.[1]).toEqual(corner);
    });
  });

  describe("a line part", () => {
    /** PART is a 44 by 32 line part with its handles on the middle of its sides. */
    const PART = body("p", { x: 178, y: 4 }, "under", { width: 44, height: 32 });

    it("should run its lines on from its handles to meet at its center", () => {
      const lines = layout(
        [A, B, PART],
        [
          pipe("ap", end("a", 40, 20, "right"), end("p", 178, 20, "left")),
          pipe("pb", end("p", 222, 20, "right"), end("b", 400, 20, "left")),
        ],
      );
      const ap = lines.get("ap")!.drawn!;
      const pb = lines.get("pb")!.drawn!;
      expect(ap.at(-1)).toEqual({ x: 200, y: 20 });
      expect(pb[0]).toEqual({ x: 200, y: 20 });
    });

    it("should end the points of its lines at its handles, where tees and grips go", () => {
      const lines = layout(
        [A, B, PART],
        [
          pipe("ap", end("a", 40, 20, "right"), end("p", 178, 20, "left")),
          pipe("pb", end("p", 222, 20, "right"), end("b", 400, 20, "left")),
        ],
      );
      const ap = lines.get("ap")!;
      const pb = lines.get("pb")!;
      // Each line stops a tuck under the part, where the router ends a line, and an end
      // at another symbol stays where it is drawn.
      expect(ap.points.at(-1)!.x).toBeCloseTo(178 + Route.TUCK);
      expect(pb.points[0].x).toBeCloseTo(222 - Route.TUCK);
      expect(ap.points[0]).toEqual(ap.drawn![0]);
    });

    it("should stop a line with no tube at its handle, as at an instrument tap", () => {
      const above = body("c", { x: 180, y: -200 });
      const lines = layout(
        [above, PART],
        [
          pipe("cp", end("c", 200, -160, "bottom"), end("p", 200, 4, "top"), {
            draw: {},
            width: 1,
          }),
        ],
      );
      const cp = lines.get("cp")!;
      expect(cp.drawn).toBeUndefined();
      expect(cp.points.at(-1)!.y).toBeLessThan(20);
    });

    it("should draw a line that meets no part along its points alone", () => {
      expect(layout([A, B, PART], [A_TO_B]).get("ab")!.drawn).toBeUndefined();
    });

    it("should meet a handle off its axis outside its body, never under it", () => {
      const offset = body("a", { x: 0, y: 5 });
      const ap = layout(
        [offset, PART],
        [pipe("ap", end("a", 40, 25, "right"), end("p", 178, 20, "left"))],
      ).get("ap")!.points;
      const inside = ap.filter((p) => p.x > 178);
      expect(inside.every((p) => p.y === 20)).toBe(true);
    });

    it("should keep the lines of other symbols out of its body", () => {
      const { points } = layout([A, B, PART], [A_TO_B]).get("ab")!;
      expect(crosses(points, PART.box)).toBe(false);
    });
  });

  it("should round the inside corners of a tee in its branch", () => {
    const j = body("j", { x: 215, y: 15 }, "center", { width: 10, height: 10 });
    const below = body("c", { x: 200, y: 200 });
    const lines = layout(
      [A, B, j, below],
      [
        pipe("aj", end("a", 40, 20, "right"), end("j", 215, 20, "left")),
        pipe("jb", end("j", 225, 20, "right"), end("b", 400, 20, "left")),
        pipe("jc", end("j", 220, 25, "bottom"), end("c", 220, 200, "top")),
      ],
    );
    const branch = lines.get("jc")!.joint!;
    expect(branch.shapes).toHaveLength(2);
    // The branch's medium stops at the edge of the main's bore.
    expect(branch.ends[0].stop).toBe(Lines.tubeWidth(2) / 2 - 1.5);
    expect(lines.get("aj")!.joint?.shapes ?? []).toEqual([]);
    expect(lines.get("jb")!.joint?.shapes ?? []).toEqual([]);
  });

  describe("tee fittings", () => {
    const junction: Lines.Body = {
      ...body("j", { x: 204, y: 4 }, "center", { width: 32, height: 32 }),
      arms: ["left", "right", "bottom"],
    };
    const below = body("c", { x: 200, y: 200 });
    const branches = [
      pipe("aj", end("a", 40, 20, "right"), end("j", 204, 20, "left")),
      pipe("jb", end("j", 236, 20, "right"), end("b", 400, 20, "left")),
      pipe("jc", end("j", 220, 36, "bottom"), end("c", 220, 200, "top")),
    ];

    it("should align a tee's open arms when the first pipe is offset by one pixel", () => {
      const vent = body("b", { x: 400, y: 1 });
      const lines = layout(
        [junction, vent],
        [pipe("jb", end("j", 236, 20, "right"), end("b", 400, 21, "left"))],
      );
      expect(lines.get("jb")!.points[0]).toEqual({ x: 220, y: 21 });
      const tips = [...lines.values()].filter((l) => l.openArm).map((l) => l.points[1]);
      expect(tips).toEqual([
        { x: 204, y: 21 },
        { x: 220, y: 37 },
      ]);
    });

    it("should keep a bend for a shift wider than half the tube", () => {
      const vent = body("b", { x: 400, y: 6 });
      const shifted = pipe("jb", end("j", 236, 20, "right"), end("b", 400, 26, "left"));
      const lines = layout(
        [A, junction, vent, below],
        [branches[0], shifted, branches[2]],
      );
      const line = lines.get("jb")!;
      expect(line.points.map((p) => p.y)).toEqual([20, 20, 26, 26]);
      expect(line.points[1].x).toBe(line.points[2].x);
      expect(line.drawn).toBeUndefined();
    });

    it("should replace each open arm in place as a pipe joins the tee", () => {
      const store = Lines.createStore();
      for (const count of [0, 1, 2, 3]) {
        const pipes = branches.slice(0, count);
        const lines = layout([A, B, below, { ...junction, fitting: "olet" }], pipes);
        store.commit({
          lines: [...lines.values()],
          bodies: new Map(),
          meets: new Map(),
          unrouted: new Set(),
        });
        expect(store.get().map((l) => l.key)).toEqual(pipes.map((p) => p.key));
        expect(store.drawn()).toHaveLength(3);
        expect(store.drawn().filter((l) => l.openArm)).toHaveLength(3 - count);
        expect(store.drawn().flatMap((l) => l.joint?.shapes ?? [])).not.toHaveLength(0);
        expect(
          store
            .drawn()
            .flatMap((l) => l.fittings ?? [])
            .filter((f) => f?.look === "olet"),
        ).toHaveLength(1);
      }
    });

    it("should match a pipe's width and leave signal lines free of pipe arms", () => {
      const wide = { ...branches[0], width: Lines.tubeWidth(4), strokeWidth: 4 };
      const lines = layout([A, junction], [wide]);
      expect([...lines.values()].map((l) => l.width)).toEqual([20, 20, 20]);
      const signal = { ...branches[0], draw: { dashed: true }, width: 2 };
      expect(layout([A, junction], [signal]).size).toBe(1);
    });

    // tee lays out a run from a to b through a tee, and a branch down to c. wide sets
    // which arms of the run draw a size wider than the branch.
    const tee = (
      fitting: Lines.Body["fitting"],
      wide: "none" | "left" | "both" = "none",
    ) => {
      const j = {
        ...body("j", { x: 215, y: 15 }, "center", { width: 10, height: 10 }),
        fitting,
      };
      const below = body("c", { x: 200, y: 200 });
      const sized = { width: Lines.tubeWidth(3), strokeWidth: 3 };
      const left = wide === "none" ? {} : sized;
      const right = wide === "both" ? sized : {};
      return layout(
        [A, B, j, below],
        [
          pipe("aj", end("a", 40, 20, "right"), end("j", 215, 20, "left"), left),
          pipe("jb", end("j", 225, 20, "right"), end("b", 400, 20, "left"), right),
          pipe("jc", end("j", 220, 25, "bottom"), end("c", 220, 200, "top")),
        ],
      );
    };

    it("should draw a tee's ends look on every arm past the fillets", () => {
      const lines = tee("flanged");
      const reach = Lines.tubeWidth(2) / 2;
      const look = { look: "flanged", at: reach + 3 + 1.5 };
      expect(lines.get("aj")!.fittings).toEqual([undefined, look]);
      expect(lines.get("jb")!.fittings).toEqual([look, undefined]);
      expect(lines.get("jc")!.fittings).toEqual([look, undefined]);
    });

    it("should flare an olet on the branch alone", () => {
      const lines = tee("olet");
      expect(lines.get("aj")!.fittings).toEqual([undefined, undefined]);
      expect(lines.get("jc")!.fittings?.[0]?.look).toBe("olet");
    });

    it("should draw a block once, on the widest arm", () => {
      const lines = tee("block", "both");
      const looks = [...lines.values()].flatMap((ln) =>
        (ln.fittings ?? []).filter((f) => f?.look === "block"),
      );
      expect(looks).toEqual([
        { look: "block", at: 0, half: Lines.tubeWidth(3) / 2 + 3.5 },
      ]);
    });

    it("should start a thin run's look past its taper, at its own size", () => {
      const lines = tee("welded", "left");
      const jb = lines.get("jb")!;
      const taper = jb.joint!.ends[0].reach;
      // Past where the look would start on a run of one size.
      expect(taper).toBeGreaterThan(Lines.tubeWidth(3) / 2 + 2.5);
      expect(jb.fittings?.[0]).toEqual({ look: "welded", at: taper });
      expect(lines.get("aj")!.fittings?.[1]?.half).toBeUndefined();
      expect(lines.get("jc")!.fittings?.[0]?.half).toBeUndefined();
    });

    // two lays out a run from a to b through a tee, with no branch.
    const two = (fitting: Lines.Body["fitting"]) =>
      layout(
        [
          A,
          B,
          {
            ...body("j", { x: 215, y: 15 }, "center", { width: 10, height: 10 }),
            fitting,
          },
        ],
        [
          pipe("aj", end("a", 40, 20, "right"), end("j", 215, 20, "left")),
          pipe("jb", end("j", 225, 20, "right"), end("b", 400, 20, "left")),
        ],
      );

    it("should draw a block where only two pipes meet it", () => {
      const looks = [...two("block").values()].flatMap((ln) =>
        (ln.fittings ?? []).filter((f) => f?.look === "block"),
      );
      expect(looks).toHaveLength(1);
    });

    it("should draw no ends look where only two pipes meet a tee", () => {
      const lines = two("flanged");
      expect(lines.get("aj")!.fittings).toEqual([undefined, undefined]);
      expect(lines.get("jb")!.fittings).toEqual([undefined, undefined]);
    });

    // short lays out a tee whose branch runs to c, a symbol at x and y with the look
    // at its handle: on its top below the tee, or on its left side further over.
    const short = (x: number, y: number, fitting?: Lines.End["fitting"]) => {
      const j = {
        ...body("j", { x: 215, y: 15 }, "center", { width: 10, height: 10 }),
        fitting: "grooved" as const,
      };
      const target =
        x === 200
          ? { ...end("c", 220, y, "top"), fitting }
          : { ...end("c", x, y + 20, "left"), fitting };
      return layout(
        [A, B, j, body("c", { x, y })],
        [
          pipe("aj", end("a", 40, 20, "right"), end("j", 215, 20, "left")),
          pipe("jb", end("j", 225, 20, "right"), end("b", 400, 20, "left")),
          pipe("jc", end("j", 220, 25, "bottom"), target),
        ],
      );
    };

    it("should draw a tee's look on a branch that holds it and the part's look", () => {
      const jc = short(200, 60, "grooved").get("jc")!;
      expect(jc.fittings?.[0]?.look).toBe("grooved");
      expect(jc.fittings?.[1]).toEqual({ look: "grooved", at: 1 });
    });

    it("should leave out a tee's look that would run into the part's look", () => {
      const lines = short(200, 40, "grooved");
      expect(lines.get("jc")!.fittings).toEqual([
        undefined,
        { look: "grooved", at: 1 },
      ]);
      expect(lines.get("aj")!.fittings?.[1]?.look).toBe("grooved");
    });

    it("should leave out a tee's look that would run into a corner", () => {
      const jc = short(300, 20).get("jc")!;
      expect(jc.points.slice(0, 2)).toEqual([
        { x: 220, y: 20 },
        { x: 220, y: 40 },
      ]);
      expect(jc.fittings?.[0]).toBeUndefined();
    });

    it("should draw one look on a run too short for the looks of two tees", () => {
      // Two tees 30 px apart on one run, each with a branch down to its own symbol.
      const tee = (key: string, x: number) => ({
        ...body(key, { x: x - 5, y: 15 }, "center", { width: 10, height: 10 }),
        fitting: "grooved" as const,
      });
      const lines = layout(
        [
          A,
          B,
          tee("j", 220),
          tee("k", 250),
          body("c", { x: 160, y: 200 }),
          body("d", { x: 260, y: 200 }),
        ],
        [
          pipe("aj", end("a", 40, 20, "right"), end("j", 215, 20, "left")),
          pipe("jk", end("j", 225, 20, "right"), end("k", 245, 20, "left")),
          pipe("kb", end("k", 255, 20, "right"), end("b", 400, 20, "left")),
          pipe("jc", end("j", 220, 25, "bottom"), end("c", 180, 200, "top")),
          pipe("kd", end("k", 250, 25, "bottom"), end("d", 280, 200, "top")),
        ],
      );
      const jk = lines.get("jk")!;
      expect(jk.points).toEqual([
        { x: 220, y: 20 },
        { x: 250, y: 20 },
      ]);
      expect(jk.fittings).toEqual([{ look: "grooved", at: 11 }, undefined]);
      expect(lines.get("aj")!.fittings?.[1]?.look).toBe("grooved");
      expect(lines.get("kb")!.fittings?.[0]?.look).toBe("grooved");
    });

    it("should draw nothing at a plain tee", () => {
      const lines = tee("plain");
      expect(lines.get("jc")!.fittings).toEqual([undefined, undefined]);
    });
  });

  it("should leave signal lines out of the joints of a tee", () => {
    const j = body("j", { x: 215, y: 15 }, "center", { width: 10, height: 10 });
    const below = body("c", { x: 200, y: 200 });
    const signal = { draw: { dashed: true }, width: 2 };
    const lines = layout(
      [A, B, j, below],
      [
        pipe("aj", end("a", 40, 20, "right"), end("j", 215, 20, "left")),
        pipe("jb", end("j", 225, 20, "right"), end("b", 400, 20, "left")),
        pipe("jc", end("j", 220, 25, "bottom"), end("c", 220, 200, "top"), signal),
      ],
    );
    expect(lines.get("jc")!.joint).toBeUndefined();
    expect(lines.get("aj")!.joint?.shapes ?? []).toEqual([]);
  });

  it("should meet signal lines at a junction as one straight tee", () => {
    // The junction's center sits below the run, so the lines decide where the tee sits.
    const j = body("j", { x: 215, y: 17 }, "center", { width: 10, height: 10 });
    const below = body("c", { x: 200, y: 200 });
    const signal = { draw: { dashed: true }, width: 2 };
    const lines = layout(
      [A, B, j, below],
      [
        pipe("aj", end("a", 40, 20, "right"), end("j", 215, 20, "left"), signal),
        pipe("jb", end("j", 225, 20, "right"), end("b", 400, 20, "left"), signal),
        pipe("jc", end("j", 220, 27, "bottom"), end("c", 220, 200, "top"), signal),
      ],
    );
    const aj = lines.get("aj")!.points;
    const jb = lines.get("jb")!.points;
    const jc = lines.get("jc")!.points;
    expect(aj.at(-1)).toEqual(jb[0]);
    expect(jc[0]).toEqual(jb[0]);
    expect(new Set([...aj, ...jb].map((p) => p.y))).toEqual(new Set([20]));
    expect(new Set(jc.map((p) => p.x))).toEqual(new Set([220]));
  });

  describe("a line being drawn", () => {
    const C = body("c", { x: 180, y: 200 });
    const FREE = body("free", { x: 300, y: 25 }, "free", { width: 0, height: 0 });
    const DRAFT = pipe(
      Lines.DRAFT,
      end("c", 200, 200, "top"),
      end("free", 300, 25, "left"),
      {
        bends: [
          { x: 200, y: 25 },
          { x: 300, y: 25 },
        ],
        unfinished: true,
      },
    );

    it.each([true, false])(
      "should preview a tee without changing its hit path (elbow %s)",
      (elbow) => {
        const at = { x: 200, y: 20 };
        const top = body("top", { x: 180.6, y: -200 });
        const host = elbow
          ? pipe("ab", A_TO_B.source, end("c", 200, 200, "top"), { bends: [at] })
          : A_TO_B;
        const branch = pipe(
          Lines.DRAFT,
          end("top", 200.6, -160, "bottom"),
          end("free", 200, 20, "left"),
          { unfinished: true, bends: [at] },
        );
        const bodies = [A, B, C, top, FREE];
        const original = layout(bodies, [host]).get("ab")!;
        const { lines } = Lines.layout({
          bodies: new Map(bodies.map((b) => [b.key, b])),
          pipes: [host, branch],
          join: { key: "ab", part: 0, after: elbow ? 2 : 1, at },
          cache: Route.createCache(),
        });
        expect(lines[0].points).toEqual(original.points);
        expect(lines.flatMap((l) => l.joint?.shapes ?? [])).toHaveLength(2);
        expect(lines.flatMap((l) => l.bridges)).toEqual([]);
      },
    );

    it("should split an eased pipe at the new tee without adding grips", () => {
      const at = { x: 110, y: 20 };
      const j = body("j", { x: 215, y: 15 }, "center", { width: 10, height: 10 });
      const left = body("a", { x: 0, y: 5 });
      const top = body("top", { x: 90, y: -200 });
      const host = pipe("aj", end("a", 40, 25, "right"), end("j", 215, 20, "left"));
      const right = pipe("jb", end("j", 225, 20, "right"), A_TO_B.target);
      const branch = pipe(
        Lines.DRAFT,
        end("top", 110, -160, "bottom"),
        end("free", 110, 20, "left"),
        { unfinished: true, bends: [at] },
      );
      const bodies = [left, j, B, top, FREE];
      const original = layout(bodies, [host, right]).get("aj")!;
      expect(original.drawn?.map((p) => p.y)).toEqual([25, 25, 20, 20]);
      const { lines } = Lines.layout({
        bodies: new Map(bodies.map((b) => [b.key, b])),
        pipes: [host, right, branch],
        join: { key: "aj", part: 0, after: 1, at },
        cache: Route.createCache(),
      });
      expect(lines[0].points).toEqual(original.points);
      expect(lines[0].drawn?.map((p) => p.x)).toEqual([38, 62, 86, 110, 110, 220]);
      expect(lines[0].drawn?.map((p) => p.y)).toEqual([25, 25, 20, 20, 20, 20]);
      expect(lines.flatMap((l) => l.joint?.shapes ?? [])).toHaveLength(2);
      expect(original.points).toHaveLength(2);
    });

    it("should never move a placed line, even one it runs beside", () => {
      const lines = layout([A, B, C, FREE], [A_TO_B, DRAFT]);
      expect(lines.get("ab")?.points).toEqual([
        { x: 38, y: 20 },
        { x: 402, y: 20 },
      ]);
      expect(lines.get(Lines.DRAFT)?.points).toEqual(
        expect.arrayContaining(DRAFT.bends),
      );
    });

    it("should never decide where a tee sits", () => {
      const j = body("j", { x: 215, y: 15 }, "center", { width: 10, height: 10 });
      const below = body("d", { x: 206, y: 200 });
      const toBelow = pipe(
        "jd",
        end("j", 220, 25, "bottom"),
        end("d", 226, 200, "top"),
      );
      const aj = pipe("aj", end("a", 40, 20, "right"), end("j", 215, 20, "left"));
      const jb = pipe("jb", end("j", 225, 20, "right"), end("b", 400, 20, "left"));
      const teeOf = (branch: Lines.Pipe): xy.XY | undefined =>
        layout([A, B, j, below], [aj, jb, branch]).get("aj")!.points.at(-1);
      expect(teeOf(toBelow)).toEqual({ x: 226, y: 20 });
      expect(teeOf({ ...toBelow, unfinished: true })).toEqual({ x: 220, y: 20 });
    });
  });

  it("should leave out a line whose symbol is missing", () => {
    expect(layout([A], [A_TO_B]).size).toBe(0);
  });

  it("should bridge the line of higher rank over a wider line", () => {
    const C = body("c", { x: 200, y: -200 });
    const D = body("d", { x: 200, y: 200 });
    const lines = layout(
      [A, B, C, D],
      [
        { ...A_TO_B, rank: 1 },
        pipe("cd", end("c", 220, -160, "bottom"), end("d", 220, 200, "top"), {
          strokeWidth: 4,
          width: Lines.tubeWidth(4),
        }),
      ],
    );
    expect(lines.get("cd")?.bridges).toEqual([]);
    expect(lines.get("ab")?.bridges).toEqual([
      { at: { x: 220, y: 20 }, under: Lines.tubeWidth(4), direction: { x: 0, y: 1 } },
    ]);
  });

  describe("walls", () => {
    /** container is a container 120 wide and 160 tall at (200, -60), with a box
     * outline whose wall runs 1.8 in from its edge. The line from a to b runs through
     * it at y = 20. */
    const container = (kind: schematic.WallKind): Lines.Body => {
      const wall: schematic.Wall = {
        kind,
        outline: { type: "builtin", name: "outline_box" },
        dimensions: { width: 120, height: 160 },
      };
      return {
        ...body("c", { x: 200, y: -60 }, "through", { width: 120, height: 160 }),
        wall: { kind, rings: GroupBox.boundaryOf(wall, { x: 200, y: -60 }) },
      };
    };

    it("should mark where a pipe passes through the wall of a container", () => {
      const lines = layout([A, B, container("sealed")], [A_TO_B]);
      const found = lines.get("ab")?.wallCrossings ?? [];
      expect(found.map(({ mark, at, out, pins }) => ({ mark, at, out, pins }))).toEqual(
        [
          { mark: "port", at: { x: 201.8, y: 20 }, out: { x: -1, y: 0 }, pins: [0] },
          { mark: "port", at: { x: 318.2, y: 20 }, out: { x: 1, y: 0 }, pins: [0] },
        ],
      );
    });

    it("should mark where a wire passes through a wall with the mark of a wire", () => {
      const lines = layout(
        [A, B, container("enclosure")],
        [{ ...A_TO_B, draw: {}, wire: true, width: 1.5 }],
      );
      expect(lines.get("ab")?.wallCrossings?.map((c) => c.mark)).toEqual([
        "gland",
        "gland",
      ]);
    });
  });
});
