// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, scale, xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const BELOW: render.Pass = { key: "below", canvas: "lower2d" };
const LINES: render.Pass = { key: "lines", canvas: "gl" };
const ABOVE: render.Pass = { key: "above", canvas: "upper2d" };
const TOP: render.Pass = { key: "top", canvas: "upper2d" };
const PASSES = [BELOW, LINES, ABOVE, TOP];

const CTX: render.LayoutContext = {
  region: box.construct(0, 0, 100, 100),
  canvases: ["lower2d", "gl", "upper2d"],
  pointer: null,
};

interface StubLayout {
  // The passes that the stub hits in, or true for each of its passes.
  hits: boolean | readonly render.Pass[];
}

// Stub logs each draw and each hit question as its key and pass.
class Stub implements render.Element<render.LayoutContext, StubLayout, string> {
  readonly passes: readonly render.Pass[];
  private readonly key: string;
  private readonly hits: StubLayout["hits"];
  private readonly log: string[];
  private readonly throws: boolean;
  afterHit: string | null | undefined = undefined;

  constructor(
    key: string,
    passes: render.Pass[],
    log: string[],
    {
      hits = false,
      throws = false,
    }: { hits?: StubLayout["hits"]; throws?: boolean } = {},
  ) {
    this.key = key;
    this.passes = passes;
    this.log = log;
    this.hits = hits;
    this.throws = throws;
  }

  layout(): StubLayout {
    return { hits: this.hits };
  }

  hit({ hits }: StubLayout, _: xy.XY, pass: render.Pass): string | null {
    this.log.push(`hit ${this.key} ${pass.key}`);
    return hits === true || (hits !== false && hits.includes(pass)) ? this.key : null;
  }

  draw(_: StubLayout, { pass, hit }: render.DrawContext<string>): void {
    if (this.throws) throw new Error(`${this.key} failed`);
    this.log.push(`${this.key} ${pass.key}${hit == null ? "" : " hit"}`);
  }

  afterDraw(_: StubLayout, hit: string | null): void {
    this.afterHit = hit;
  }
}

// Picker is a Stub that picks the key of its hit in capitals.
class Picker
  extends Stub
  implements render.Element<render.LayoutContext, StubLayout, string, string>
{
  pick(_: StubLayout, hit: string): string {
    return hit.toUpperCase();
  }
}

const entries = (...stubs: Stub[]): render.Entry[] =>
  stubs.map((s) => render.entry(s, s.layout()));

// RENDER holds the 2D canvases that the draws reset.
const RENDER = canvasTest.record();

// drawsOn returns an element that runs draw on the upper 2D canvas of r in the pass
// ABOVE.
const drawsOn = (
  r: canvasTest.Recorder,
  draw: (canvas: canvasTest.Recorder["upper2d"]) => void,
): render.Entry =>
  render.entry(
    { passes: [ABOVE], layout: () => null, draw: () => draw(r.upper2d) },
    null,
  );

// ops returns the names of the calls that change or use the state of canvas.
const ops = (canvas: canvasTest.Recorder["upper2d"]): string[] =>
  canvas.calls
    .map(({ op }) => op)
    .filter((op) => ["save", "restore", "setTransform", "fillRect"].includes(op));

describe("render.Element", () => {
  describe("isElement", () => {
    it("should accept an object with passes, a layout, and a draw", () => {
      expect(render.isElement(new Stub("a", [ABOVE], []))).toBe(true);
    });

    it.each<[string, object]>([
      ["no passes", { layout: () => null, draw: () => {} }],
      ["no layout", { passes: [ABOVE], draw: () => {} }],
      [
        "a layout that is not a function",
        { passes: [ABOVE], layout: 1, draw: () => {} },
      ],
      ["no draw", { passes: [ABOVE], layout: () => null }],
    ])("should reject an object with %s", (_, c) => {
      expect(render.isElement(c)).toBe(false);
    });
  });

  describe("drawPasses", () => {
    it("should draw each pass in order, and the entries of a pass in order", () => {
      const log: string[] = [];
      const e = entries(
        new Stub("a", [BELOW, ABOVE], log),
        new Stub("b", [TOP], log),
        new Stub("c", [LINES, ABOVE], log),
      );
      expect(render.drawPasses(PASSES, e, CTX.canvases, RENDER)).toEqual([]);
      expect(log).toEqual(["a below", "c lines", "a above", "c above", "b top"]);
    });

    it("should draw only the passes on the canvases of the frame", () => {
      const log: string[] = [];
      const e = entries(
        new Stub("a", [BELOW, ABOVE], log),
        new Stub("c", [LINES], log),
      );
      render.drawPasses(PASSES, e, ["upper2d"], RENDER);
      expect(log).toEqual(["a above"]);
    });

    it("should draw the other entries after one throws, and return its error", () => {
      const log: string[] = [];
      const e = entries(
        new Stub("a", [ABOVE], log, { throws: true }),
        new Stub("b", [ABOVE], log),
      );
      const errors = render.drawPasses(PASSES, e, CTX.canvases, RENDER);
      expect(errors).toEqual([new Error("a failed")]);
      expect(log).toEqual(["b above"]);
    });

    it("should put back the 2D canvas of a pass after each element", () => {
      const r = canvasTest.record();
      const e = [
        drawsOn(r, (c) => c.setTransform(scale.XY.translate(10, 10))),
        drawsOn(r, (c) => c.fillRect(0, 0, 1, 1)),
      ];
      expect(render.drawPasses(PASSES, e, CTX.canvases, r)).toEqual([]);
      expect(ops(r.upper2d)).toEqual([
        "save",
        "setTransform",
        "restore",
        "save",
        "fillRect",
        "restore",
      ]);
    });

    it("should draw the next element unshifted when one throws before its own save", () => {
      const r = canvasTest.record();
      const e = [
        drawsOn(r, (c) => {
          c.setTransform(scale.XY.translate(10, 10));
          throw new Error("a failed");
        }),
        drawsOn(r, (c) => c.fillRect(0, 0, 1, 1)),
      ];
      expect(render.drawPasses(PASSES, e, CTX.canvases, r)).toEqual([
        new Error("a failed"),
      ]);
      expect(ops(r.upper2d)).toEqual([
        "save",
        "setTransform",
        "restore",
        "save",
        "fillRect",
        "restore",
      ]);
    });

    it("should undo every save that an element leaves open", () => {
      const r = canvasTest.record();
      const e = [
        drawsOn(r, (c) => {
          c.save();
          c.save();
          throw new Error("a failed");
        }),
        drawsOn(r, (c) => c.fillRect(0, 0, 1, 1)),
      ];
      render.drawPasses(PASSES, e, CTX.canvases, r);
      expect(r.upper2d.saves).toBe(0);
      expect(ops(r.upper2d).slice(0, 7)).toEqual([
        "save",
        "save",
        "save",
        "restore",
        "restore",
        "restore",
        "save",
      ]);
    });

    it("should leave the 2D canvases alone in a GL pass", () => {
      const r = canvasTest.record();
      const log: string[] = [];
      render.drawPasses(PASSES, entries(new Stub("c", [LINES], log)), ["gl"], r);
      expect(log).toEqual(["c lines"]);
      expect(r.upper2d.calls).toEqual([]);
      expect(r.lower2d.calls).toEqual([]);
    });

    describe("stats", () => {
      // timed returns the 2D canvases of a recorder and stats that read clock.
      const timed = (clock: () => number) => {
        const r = canvasTest.record();
        return {
          lower2d: r.lower2d,
          upper2d: r.upper2d,
          overlay2d: r.overlay2d,
          stats: new render.Stats(clock),
        };
      };

      // texts returns an element that draws count texts in the pass ABOVE.
      const texts = (stats: render.Stats, count: number): render.Entry =>
        render.entry(
          {
            passes: [ABOVE],
            layout: () => null,
            draw: () => {
              for (let i = 0; i < count; i++) stats.addText();
            },
          },
          null,
        );

      it("should time each pass that draws an entry in the request that draws it", () => {
        const times = [0, 1, 3, 6, 10, 15];
        const ctx = timed(() => times.shift() ?? 0);
        ctx.stats.enabled = true;
        ctx.stats.beginRequest("plot");
        const e = entries(
          new Stub("a", [BELOW, ABOVE], []),
          new Stub("c", [LINES], []),
        );
        render.drawPasses(PASSES, e, CTX.canvases, ctx);
        ctx.stats.endRequest(15);
        expect(ctx.stats.read().requests.plot.passes).toEqual({
          below: { renders: 1, cpu: 1, text: 0 },
          lines: { renders: 1, cpu: 3, text: 0 },
          above: { renders: 1, cpu: 5, text: 0 },
        });
      });

      it("should count the text of a pass in the pass and in its request", () => {
        const ctx = timed(() => 0);
        ctx.stats.enabled = true;
        ctx.stats.beginRequest("plot");
        render.drawPasses(PASSES, [texts(ctx.stats, 3)], CTX.canvases, ctx);
        ctx.stats.addText();
        ctx.stats.endRequest(0);
        const { plot } = ctx.stats.read().requests;
        expect(plot.passes.above.text).toBe(3);
        expect(plot.text).toBe(4);
      });

      it("should add up the draws of a pass over frames", () => {
        const ctx = timed(() => 0);
        ctx.stats.enabled = true;
        for (let i = 0; i < 2; i++) {
          ctx.stats.beginRequest("plot");
          render.drawPasses(PASSES, [texts(ctx.stats, 2)], CTX.canvases, ctx);
          ctx.stats.endRequest(0);
        }
        expect(ctx.stats.read().requests.plot.passes).toEqual({
          above: { renders: 2, cpu: 0, text: 4 },
        });
      });

      it("should end a pass when its entry throws", () => {
        const ctx = timed(() => 0);
        ctx.stats.enabled = true;
        const e = entries(new Stub("a", [ABOVE], [], { throws: true }));
        render.drawPasses(PASSES, e, CTX.canvases, ctx);
        ctx.stats.addText();
        expect(ctx.stats.read().outside.passes).toEqual({
          above: { renders: 1, cpu: 0, text: 0 },
        });
      });

      it("should end a pass when its canvas throws outside the entry", () => {
        const ctx = timed(() => 0);
        ctx.stats.enabled = true;
        const err = new Error("save failed");
        vi.spyOn(ctx.upper2d, "save").mockImplementation(() => {
          throw err;
        });
        expect(() =>
          render.drawPasses(PASSES, [texts(ctx.stats, 1)], CTX.canvases, ctx),
        ).toThrow(err);
        ctx.stats.addText();
        const { outside } = ctx.stats.read();
        expect(outside.text).toBe(1);
        expect(outside.passes).toEqual({ above: { renders: 1, cpu: 0, text: 0 } });
      });

      it("should record nothing and read no clock while stats are off", () => {
        const clock = vi.fn(() => 0);
        const ctx = timed(clock);
        render.drawPasses(PASSES, [texts(ctx.stats, 1)], CTX.canvases, ctx);
        expect(clock).not.toHaveBeenCalled();
        expect(ctx.stats.read().outside.passes).toEqual({});
      });

      it("should give a copy of the passes on a read, and clear them on a reset", () => {
        const ctx = timed(() => 0);
        ctx.stats.enabled = true;
        render.drawPasses(PASSES, [texts(ctx.stats, 1)], CTX.canvases, ctx);
        ctx.stats.read(true).outside.passes.above.text = 10;
        expect(ctx.stats.read().outside.passes).toEqual({});
      });
    });
  });

  describe("findHit", () => {
    it("should ask from the top pass down, and give the hit to the first only", () => {
      const log: string[] = [];
      const below = new Stub("below", [BELOW], log, { hits: true });
      const top = new Stub("top", [TOP], log, { hits: true });
      const e = entries(top, below);
      expect(render.findHit(PASSES, e, xy.ZERO)).toBe(e[0]);
      expect(log).toEqual(["hit top top"]);
      render.drawPasses(PASSES, e, CTX.canvases, RENDER);
      expect(log.slice(1)).toEqual(["below below", "top top hit"]);
    });

    it("should ask the last entry of a pass first", () => {
      const log: string[] = [];
      const e = entries(
        new Stub("first", [ABOVE], log, { hits: true }),
        new Stub("last", [ABOVE], log, { hits: true }),
      );
      expect(render.findHit(PASSES, e, xy.ZERO)).toBe(e[1]);
      expect(log).toEqual(["hit last above"]);
    });

    it("should ask an entry once in each of its passes, with the pass", () => {
      const log: string[] = [];
      const e = entries(new Stub("a", [ABOVE, TOP], log), new Stub("b", [LINES], log));
      expect(render.findHit(PASSES, e, xy.ZERO)).toBeNull();
      expect(log).toEqual(["hit a top", "hit a above", "hit b lines"]);
    });

    it("should give the hit to an element drawn over the low pass of another", () => {
      const log: string[] = [];
      const low = new Stub("low", [BELOW, TOP], log, { hits: [BELOW] });
      const over = new Stub("over", [ABOVE], log, { hits: true });
      const e = entries(over, low);
      expect(render.findHit(PASSES, e, xy.ZERO)).toBe(e[0]);
      expect(log).toEqual(["hit low top", "hit over above"]);
      for (const en of e) en.afterDraw();
      expect(low.afterHit).toBeNull();
    });

    it("should give the hit to the side effects of its element only", () => {
      const log: string[] = [];
      const hit = new Stub("hit", [TOP], log, { hits: true });
      const missed = new Stub("missed", [ABOVE], log, { hits: true });
      const e = entries(missed, hit);
      render.findHit(PASSES, e, xy.ZERO);
      for (const en of e) en.afterDraw();
      expect(hit.afterHit).toBe("hit");
      expect(missed.afterHit).toBeNull();
    });
  });

  describe("pick", () => {
    it("should give what the element picks for the hit that it took", () => {
      const picker = new Picker("picker", [TOP], [], { hits: true });
      const en = render.entry(picker, picker.layout());
      expect(render.findHit(PASSES, [en], xy.ZERO)).toBe(en);
      expect(en.pick()).toBe("PICKER");
    });

    it("should give null before the element takes a hit", () => {
      const picker = new Picker("picker", [TOP], []);
      const en = render.entry(picker, picker.layout());
      expect(en.pick()).toBeNull();
      expect(render.findHit(PASSES, [en], xy.ZERO)).toBeNull();
      expect(en.pick()).toBeNull();
    });

    it("should give null for an element that picks nothing", () => {
      const [en] = entries(new Stub("stub", [TOP], [], { hits: true }));
      expect(render.findHit(PASSES, [en], xy.ZERO)).toBe(en);
      expect(en.pick()).toBeNull();
    });
  });

  describe("drawsOn", () => {
    it("should be true when a pass draws on one of the canvases", () => {
      expect(render.drawsOn([BELOW, TOP], ["upper2d"])).toBe(true);
      expect(render.drawsOn([BELOW, LINES], ["upper2d"])).toBe(false);
    });
  });
});
