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

import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const PASS: render.Pass = { key: "values", canvas: "upper2d" };
const PASSES = [PASS];
const REGION = box.construct(0, 0, 100, 100);
const CTX: render.LayoutContext = {
  region: REGION,
  canvases: ["upper2d"],
  pointer: null,
};
const RENDER = canvasTest.record();

type Layout = render.BoxedLayout | null;

// Stub draws in its box, and logs each layout, draw, and afterDraw with its key.
class Stub implements render.KeyedElement<render.LayoutContext, Layout> {
  readonly passes = PASSES;
  readonly key: string;
  box: box.Box | null;
  throws: "layout" | "draw" | "afterDraw" | null = null;
  private readonly log: string[];

  constructor(key: string, b: box.Box | null, log: string[]) {
    this.key = key;
    this.box = b;
    this.log = log;
  }

  layout(): Layout {
    this.log.push(`layout ${this.key}`);
    if (this.throws === "layout") throw new Error(`${this.key} failed`);
    return this.box == null ? null : { box: this.box };
  }

  draw(): void {
    if (this.throws === "draw") throw new Error(`${this.key} failed`);
    this.log.push(`draw ${this.key}`);
  }

  afterDraw(): void {
    if (this.throws === "afterDraw") throw new Error(`${this.key} failed`);
    this.log.push(`after ${this.key}`);
  }
}

// grown is b grown by the pixel that collect adds for anti-aliased edges, at dpr 1.
const grown = (b: box.Box): box.Box =>
  box.construct(
    { x: box.left(b) - 1, y: box.top(b) - 1 },
    { x: box.right(b) + 1, y: box.bottom(b) + 1 },
  );

const A = box.construct(10, 10, 10, 10);
const B = box.construct(50, 50, 10, 10);

// setup returns a tracker that has drawn a and b once, so it keeps their layouts.
const setup = () => {
  const log: string[] = [];
  const a = new Stub("a", A, log);
  const b = new Stub("b", B, log);
  const damage = new render.Damage<render.LayoutContext, Layout>();
  damage.collect([a, b], CTX, 1);
  damage.draw(PASSES, [a, b], CTX, [REGION], RENDER);
  log.length = 0;
  return { log, a, b, damage };
};

describe("render.Damage", () => {
  describe("collect", () => {
    it("should return the region while every element is marked", () => {
      const { a, b, damage } = setup();
      damage.mark();
      expect(damage.collect([a, b], CTX, 1)).toEqual([REGION]);
    });

    it("should return the region the first time it collects", () => {
      const log: string[] = [];
      const damage = new render.Damage<render.LayoutContext, Layout>();
      expect(damage.collect([new Stub("a", A, log)], CTX, 1)).toEqual([REGION]);
    });

    it("should return nothing when nothing is marked", () => {
      const { a, b, damage, log } = setup();
      expect(damage.collect([a, b], CTX, 1)).toEqual([]);
      expect(log).toEqual([]);
    });

    it("should return the last and the new box of a marked element, grown a pixel", () => {
      const { a, b, damage, log } = setup();
      const moved = box.construct(30, 10, 10, 10);
      a.box = moved;
      damage.mark("a");
      expect(damage.collect([a, b], CTX, 1)).toEqual([grown(A), grown(moved)]);
      expect(log).toEqual(["layout a"]);
    });

    it("should round each box out to a device pixel", () => {
      const { a, b, damage } = setup();
      a.box = box.construct(10.2, 10.2, 5, 5);
      damage.mark("a");
      const [, next] = damage.collect([a, b], CTX, 1.5);
      // 9.2 and 16.2 at 1.5 are 13.8 and 24.3, which round out to 13 and 25.
      expect(box.left(next)).toBeCloseTo(13 / 1.5);
      expect(box.right(next)).toBeCloseTo(25 / 1.5);
    });

    it("should return the last box of an element that is gone, once", () => {
      const { a, damage } = setup();
      expect(damage.collect([a], CTX, 1)).toEqual([grown(B)]);
      expect(damage.collect([a], CTX, 1)).toEqual([]);
    });

    it("should return no box for an element that draws nothing", () => {
      const { a, b, damage } = setup();
      a.box = null;
      damage.mark("a");
      expect(damage.collect([a, b], CTX, 1)).toEqual([grown(A)]);
    });

    it("should merge more than five boxes into the box that bounds them", () => {
      const log: string[] = [];
      const stubs = Array.from(
        { length: 3 },
        (_, i) => new Stub(`${i}`, box.construct(i * 20, 0, 10, 10), log),
      );
      const damage = new render.Damage<render.LayoutContext, Layout>();
      damage.draw(PASSES, stubs, CTX, [REGION], RENDER);
      stubs.forEach((s) => {
        s.box = box.translate(s.box!, { x: 0, y: 40 });
        damage.mark(s.key);
      });
      expect(damage.collect(stubs, CTX, 1)).toEqual([
        box.construct({ x: -1, y: -1 }, { x: 51, y: 51 }),
      ]);
    });

    it("should count a box that repeats once toward the five", () => {
      const log: string[] = [];
      const stubs = Array.from(
        { length: 3 },
        (_, i) => new Stub(`${i}`, box.construct(i * 30, 0, 10, 10), log),
      );
      const damage = new render.Damage<render.LayoutContext, Layout>();
      damage.draw(PASSES, stubs, CTX, [REGION], RENDER);
      stubs.forEach((s) => damage.mark(s.key));
      expect(damage.collect(stubs, CTX, 1)).toEqual(stubs.map((s) => grown(s.box!)));
    });
  });

  describe("draw", () => {
    it("should draw only the elements whose box meets the damage", () => {
      const { a, b, damage, log } = setup();
      damage.draw(PASSES, [a, b], CTX, [box.construct(45, 45, 10, 10)], RENDER);
      expect(log.filter((l) => l.startsWith("draw"))).toEqual(["draw b"]);
    });

    it("should draw the elements in order", () => {
      const { a, b, damage, log } = setup();
      damage.draw(PASSES, [b, a], CTX, [REGION], RENDER);
      expect(log.filter((l) => l.startsWith("draw"))).toEqual(["draw b", "draw a"]);
    });

    it("should draw the kept layout of an element that is not marked", () => {
      const { a, b, damage, log } = setup();
      damage.draw(PASSES, [a, b], CTX, [REGION], RENDER);
      expect(log.filter((l) => l.startsWith("layout"))).toEqual([]);
    });

    it("should lay out an element marked after the collect", () => {
      const { a, b, damage, log } = setup();
      damage.mark("a");
      damage.draw(PASSES, [a, b], CTX, [REGION], RENDER);
      expect(log.filter((l) => l.startsWith("layout"))).toEqual(["layout a"]);
    });

    it("should lay out every element again once all are marked", () => {
      const { a, b, damage, log } = setup();
      damage.mark();
      damage.draw(PASSES, [a, b], CTX, [REGION], RENDER);
      expect(log.filter((l) => l.startsWith("layout"))).toEqual([
        "layout a",
        "layout b",
      ]);
    });

    it("should run the afterDraw of every element with a layout, drawn or not", () => {
      const { a, b, damage, log } = setup();
      damage.draw(PASSES, [a, b], CTX, [A], RENDER);
      expect(log).toEqual(["draw a", "after a", "after b"]);
    });

    it("should return the error of a draw, and draw the other elements", () => {
      const { a, b, damage, log } = setup();
      a.throws = "draw";
      const errors = damage.draw(PASSES, [a, b], CTX, [REGION], RENDER);
      expect(errors).toEqual([new Error("a failed")]);
      expect(log.filter((l) => l.startsWith("draw"))).toEqual(["draw b"]);
    });

    it.each<[string, box.Box]>([
      ["drawn", REGION],
      ["not drawn", B],
    ])(
      "should return the error of the afterDraw of an element %s, and run the others",
      (_, d) => {
        const { a, b, damage, log } = setup();
        a.throws = "afterDraw";
        expect(damage.draw(PASSES, [a, b], CTX, [d], RENDER)).toEqual([
          new Error("a failed"),
        ]);
        expect(log.filter((l) => l.startsWith("after"))).toEqual(["after b"]);
      },
    );

    it("should return the error of a layout in collect once, from the draw", () => {
      const { a, b, damage, log } = setup();
      a.throws = "layout";
      damage.mark("a");
      damage.collect([a, b], CTX, 1);
      expect(damage.draw(PASSES, [a, b], CTX, [REGION], RENDER)).toEqual([
        new Error("a failed"),
      ]);
      expect(log.filter((l) => l === "layout a")).toHaveLength(1);
    });

    it("should lay out again in the next frame an element whose layout threw", () => {
      const { a, b, damage, log } = setup();
      a.throws = "layout";
      damage.mark("a");
      damage.collect([a, b], CTX, 1);
      damage.draw(PASSES, [a, b], CTX, [REGION], RENDER);
      a.throws = null;
      log.length = 0;
      damage.collect([a, b], CTX, 1);
      damage.draw(PASSES, [a, b], CTX, [REGION], RENDER);
      expect(log.filter((l) => !l.startsWith("after"))).toEqual([
        "layout a",
        "draw a",
        "draw b",
      ]);
    });

    it("should keep no layout for an element whose layout throws", () => {
      const { a, b, damage, log } = setup();
      a.throws = "layout";
      damage.mark("a");
      damage.draw(PASSES, [a, b], CTX, [REGION], RENDER);
      a.throws = null;
      log.length = 0;
      damage.draw(PASSES, [a, b], CTX, [REGION], RENDER);
      expect(log.filter((l) => !l.startsWith("after"))).toEqual([
        "layout a",
        "draw a",
        "draw b",
      ]);
    });
  });
});
