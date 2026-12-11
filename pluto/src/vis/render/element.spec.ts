// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { render } from "@/vis/render";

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
  hits: boolean;
}

// Stub logs each draw as its key and pass, and each hit question as its key.
class Stub implements render.Element<render.LayoutContext, StubLayout, string> {
  readonly passes: readonly render.Pass[];
  private readonly key: string;
  private readonly hits: boolean;
  private readonly log: string[];
  private readonly throws: boolean;
  afterHit: string | null | undefined = undefined;

  constructor(
    key: string,
    passes: render.Pass[],
    log: string[],
    { hits = false, throws = false }: { hits?: boolean; throws?: boolean } = {},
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

  hit(layout: StubLayout): string | null {
    this.log.push(`hit ${this.key}`);
    return layout.hits ? this.key : null;
  }

  draw(_: StubLayout, { pass, hit }: render.DrawContext<string>): void {
    if (this.throws) throw new Error(`${this.key} failed`);
    this.log.push(`${this.key} ${pass.key}${hit == null ? "" : " hit"}`);
  }

  afterDraw(_: StubLayout, hit: string | null): void {
    this.afterHit = hit;
  }
}

const entries = (...stubs: Stub[]): render.Entry[] =>
  stubs.map((s) => render.entry(s, s.layout()));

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

  describe("drawElements", () => {
    const afterDraws = (log: string[], ...stubs: [string, Stub][]): void =>
      stubs.forEach(([key, s]) =>
        vi.spyOn(s, "afterDraw").mockImplementation(() => log.push(`${key} after`)),
      );

    it("should draw every pass, then run each afterDraw", () => {
      const log: string[] = [];
      const a = new Stub("a", [BELOW, ABOVE], log);
      const b = new Stub("b", [TOP], log);
      afterDraws(log, ["a", a], ["b", b]);
      expect(render.drawElements(PASSES, [a, b], CTX)).toEqual([]);
      expect(log).toEqual(["a below", "a above", "b top", "a after", "b after"]);
    });

    it("should draw the other elements after a layout throws, and return its error", () => {
      const log: string[] = [];
      const failed: render.Element<render.LayoutContext, StubLayout, string> = {
        passes: [ABOVE],
        layout: () => {
          throw new Error("layout failed");
        },
        draw: () => log.push("failed above"),
      };
      const errors = render.drawElements(
        PASSES,
        [failed, new Stub("b", [ABOVE], log)],
        CTX,
      );
      expect(errors).toEqual([new Error("layout failed")]);
      expect(log).toEqual(["b above"]);
    });

    it("should run the afterDraw of the other elements after one throws", () => {
      const log: string[] = [];
      const a = new Stub("a", [ABOVE], log);
      const b = new Stub("b", [ABOVE], log);
      vi.spyOn(a, "afterDraw").mockImplementation(() => {
        throw new Error("a after failed");
      });
      afterDraws(log, ["b", b]);
      const errors = render.drawElements(PASSES, [a, b], CTX);
      expect(errors).toEqual([new Error("a after failed")]);
      expect(log).toEqual(["a above", "b above", "b after"]);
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
      expect(render.drawPasses(PASSES, e, CTX.canvases)).toEqual([]);
      expect(log).toEqual(["a below", "c lines", "a above", "c above", "b top"]);
    });

    it("should draw only the passes on the canvases of the frame", () => {
      const log: string[] = [];
      const e = entries(
        new Stub("a", [BELOW, ABOVE], log),
        new Stub("c", [LINES], log),
      );
      render.drawPasses(PASSES, e, ["upper2d"]);
      expect(log).toEqual(["a above"]);
    });

    it("should draw the other entries after one throws, and return its error", () => {
      const log: string[] = [];
      const e = entries(
        new Stub("a", [ABOVE], log, { throws: true }),
        new Stub("b", [ABOVE], log),
      );
      const errors = render.drawPasses(PASSES, e, CTX.canvases);
      expect(errors).toEqual([new Error("a failed")]);
      expect(log).toEqual(["b above"]);
    });
  });

  describe("findHit", () => {
    it("should ask from the top pass down, and give the hit to the first only", () => {
      const log: string[] = [];
      const below = new Stub("below", [BELOW], log, { hits: true });
      const top = new Stub("top", [TOP], log, { hits: true });
      const e = entries(top, below);
      expect(render.findHit(PASSES, e, xy.ZERO)).toBe(e[0]);
      expect(log).toEqual(["hit top"]);
      render.drawPasses(PASSES, e, CTX.canvases);
      expect(log.slice(1)).toEqual(["below below", "top top hit"]);
    });

    it("should ask the last entry of a pass first", () => {
      const log: string[] = [];
      const e = entries(
        new Stub("first", [ABOVE], log, { hits: true }),
        new Stub("last", [ABOVE], log, { hits: true }),
      );
      expect(render.findHit(PASSES, e, xy.ZERO)).toBe(e[1]);
      expect(log).toEqual(["hit last"]);
    });

    it("should ask an entry with several passes once", () => {
      const log: string[] = [];
      const e = entries(new Stub("a", [ABOVE, TOP], log), new Stub("b", [LINES], log));
      expect(render.findHit(PASSES, e, xy.ZERO)).toBeNull();
      expect(log).toEqual(["hit a", "hit b"]);
    });

    it("should give the hit to the side effects of its element only", () => {
      const log: string[] = [];
      const hit = new Stub("hit", [TOP], log, { hits: true });
      const missed = new Stub("missed", [ABOVE], log, { hits: true });
      const e = entries(missed, hit);
      render.findHit(PASSES, e, xy.ZERO);
      e.forEach((en) => en.afterDraw());
      expect(hit.afterHit).toBe("hit");
      expect(missed.afterHit).toBeNull();
    });
  });

  describe("drawsOn", () => {
    it("should be true when a pass draws on one of the canvases", () => {
      expect(render.drawsOn([BELOW, TOP], ["upper2d"])).toBe(true);
      expect(render.drawsOn([BELOW, LINES], ["upper2d"])).toBe(false);
    });
  });
});
