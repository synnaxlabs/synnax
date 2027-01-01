// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box, type location, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Edge } from "@/schematic/edge";
import { Straighten } from "@/schematic/straighten";
import type { Diagram } from "@/vis/diagram";

interface SymbolInput {
  x: number;
  y: number;
  /** Where each port sits from the top left corner, and the side it faces. */
  ports: Record<string, [x: number, y: number, side: location.Outer]>;
  locked?: boolean;
  keepouts?: Edge.Lines.Body["keepouts"];
  /** How lines treat the symbol. They route around it by default. */
  routing?: Edge.Lines.Body["routing"];
  /** The group that holds the symbol. */
  parent?: string;
  /** Whether the symbol stands for a group, which lines run over. */
  group?: boolean;
}

interface LineInput {
  from: [node: string, port: string];
  to: [node: string, port: string];
  bends?: xy.XY[];
  segments?: schematic.Segment[];
}

const SIZE = { width: 40, height: 40 };

// A canvas lays out the lines as the schematic does, straightens them, and lays out the
// lines of the result.
class Canvas {
  doc: schematic.Schematic;
  private readonly symbols: Record<string, SymbolInput>;

  constructor(symbols: Record<string, SymbolInput>, lines: Record<string, LineInput>) {
    this.symbols = symbols;
    this.doc = schematic.schematicZ.parse({
      key: "7f1c2a52-3f0b-4d6e-9c56-0b8f4f2f9a10",
      name: "Test",
      nodes: Object.entries(symbols).map(([key, { x, y, locked = false, parent }]) => ({
        key,
        parent,
        position: { x, y },
        locked,
        config: { variant: "symbol", spec: { type: "builtin", name: "valve" } },
      })),
      edges: Object.entries(lines).map(
        ([key, { from, to, bends = [], segments = [] }]) => ({
          key,
          source: { node: from[0], param: from[1] },
          target: { node: to[0], param: to[1] },
          config: { variant: "pipe", bends, segments },
        }),
      ),
    });
  }

  private at(key: string): xy.XY {
    return this.doc.nodes.find((n) => n.key === key)!.position;
  }

  private portsOf(key: string): Diagram.Port[] {
    return Object.entries(this.symbols[key].ports).map(
      ([param, [x, y, orientation]]) => ({
        param,
        position: xy.translate(this.at(key), { x, y }),
        orientation,
      }),
    );
  }

  private boxOf(key: string): box.Box {
    return box.construct(this.at(key), SIZE);
  }

  private bodies(): Map<string, Edge.Lines.Body> {
    return new Map(
      Object.entries(this.symbols)
        .filter(([, { group = false }]) => !group)
        .map(([key, { keepouts = [], routing = "around" }]) => [
          key,
          { key, box: this.boxOf(key), routing, keepouts },
        ]),
    );
  }

  private lines(): Edge.Lines.Line[] {
    const endOf = ({ node, param }: schematic.Handle): Edge.Lines.End => ({
      node,
      handle: this.portsOf(node).find((p) => p.param === param)!,
    });
    return Edge.Lines.layout({
      bodies: this.bodies(),
      pipes: this.doc.edges.map(({ key, source, target, config }) => ({
        key,
        source: endOf(source),
        target: endOf(target),
        draw: "tube" as const,
        bends: "bends" in config ? config.bends : [],
        segments: "segments" in config ? config.segments : [],
        strokeWidth: 2,
        width: Edge.Lines.tubeWidth(2),
      })),
      cache: Edge.Route.createCache(),
    }).lines;
  }

  straighten(...keys: string[]): number {
    const actions = Straighten.actions({
      doc: this.doc,
      keys,
      endpointOf: ({ node, param }) =>
        this.portsOf(node).find((p) => p.param === param) ?? null,
      lines: this.lines(),
      bodies: this.bodies(),
    });
    this.doc = schematic.reduceAll(this.doc, actions).next;
    return actions.length;
  }

  positions(): Record<string, xy.XY> {
    return Object.fromEntries(this.doc.nodes.map((n) => [n.key, n.position]));
  }

  bends(key: string): xy.XY[] {
    const config = this.doc.edges.find((e) => e.key === key)!.config;
    return "bends" in config ? config.bends : [];
  }

  drawn(key: string): xy.XY[] {
    return this.lines().find((l) => l.key === key)!.points;
  }
}

const LEFT: SymbolInput["ports"][string] = [0, 20, "left"];
const RIGHT: SymbolInput["ports"][string] = [40, 20, "right"];
const BOTTOM: SymbolInput["ports"][string] = [20, 40, "bottom"];
const A: SymbolInput = { x: 0, y: 0, ports: { r: RIGHT, b: BOTTOM } };

describe("Straighten.actions", () => {
  it("should line up two symbols whose ports face each other", () => {
    const canvas = new Canvas(
      { a: A, b: { x: 200, y: 12, ports: { l: LEFT } } },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    canvas.straighten("b");
    expect(canvas.positions()).toEqual({ a: { x: 0, y: 0 }, b: { x: 200, y: 0 } });
    expect(canvas.bends("ab")).toEqual([]);
    expect(canvas.drawn("ab")).toHaveLength(2);
  });

  it("should line up two symbols that sit on each other", () => {
    const canvas = new Canvas(
      { a: A, b: { x: 30, y: 6, ports: { l: LEFT } } },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    expect(canvas.drawn("ab").length).toBeGreaterThan(2);
    canvas.straighten("b");
    expect(canvas.positions()).toEqual({ a: { x: 0, y: 0 }, b: { x: 30, y: 0 } });
    expect(canvas.drawn("ab")).toHaveLength(2);
  });

  it("should not move a symbol that is past the symbol its port faces", () => {
    const canvas = new Canvas(
      { a: A, b: { x: 0, y: 6, ports: { l: LEFT } } },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    canvas.straighten("b");
    expect(canvas.positions().b).toEqual({ x: 0, y: 6 });
  });

  it("should not move a symbol when its line would run through another one", () => {
    const canvas = new Canvas(
      {
        a: A,
        b: { x: 400, y: 30, ports: { l: LEFT } },
        between: { x: 180, y: -10, ports: {} },
      },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    canvas.straighten("b");
    expect(canvas.positions().b).toEqual({ x: 400, y: 30 });
  });

  it("should still line up the other symbols when one line stays bent", () => {
    const canvas = new Canvas(
      {
        a: A,
        b: { x: 400, y: 30, ports: { l: LEFT } },
        between: { x: 180, y: -10, ports: {} },
        c: { x: 0, y: 200, ports: { r: RIGHT } },
        d: { x: 200, y: 206, ports: { l: LEFT } },
      },
      {
        ab: { from: ["a", "r"], to: ["b", "l"] },
        cd: { from: ["c", "r"], to: ["d", "l"] },
      },
    );
    canvas.straighten("b", "d");
    expect(canvas.positions().b).toEqual({ x: 400, y: 30 });
    expect(canvas.positions().d).toEqual({ x: 200, y: 200 });
  });

  it("should line up a symbol that overlaps the port of a tee", () => {
    const canvas = new Canvas(
      { a: { ...A, routing: "center" }, b: { x: 36, y: 4, ports: { l: LEFT } } },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    canvas.straighten("a", "b", "ab");
    const { a, b } = canvas.positions();
    expect(a.y).toBe(b.y);
    expect([a.x, b.x]).toEqual([0, 36]);
  });

  it("should move each member of a group with the group", () => {
    const canvas = new Canvas(
      {
        a: A,
        g: { x: 190, y: -10, ports: {}, group: true },
        b: { x: 200, y: 6, ports: { l: LEFT }, parent: "g" },
        c: { x: 260, y: 90, ports: {}, parent: "g" },
      },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    canvas.straighten("g");
    expect(canvas.positions()).toEqual({
      a: { x: 0, y: 0 },
      g: { x: 190, y: -16 },
      b: { x: 200, y: 0 },
      c: { x: 260, y: 84 },
    });
  });

  it("should straighten a selected line inside a group", () => {
    const canvas = new Canvas(
      {
        g: { x: -10, y: -10, ports: {}, group: true },
        a: { ...A, parent: "g" },
        b: { x: 200, y: 6, ports: { l: LEFT }, parent: "g" },
      },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    canvas.straighten("ab");
    expect(canvas.positions().g).toEqual({ x: -10, y: -10 });
    expect(canvas.drawn("ab")).toHaveLength(2);
  });

  it("should move no part of a group that places its own parts", () => {
    const canvas = new Canvas(
      {
        g: { x: -10, y: -10, ports: {}, group: true },
        a: { ...A, parent: "g" },
        b: { x: 200, y: 6, ports: { l: LEFT }, parent: "g" },
      },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    canvas.doc.nodes.find((n) => n.key === "g")!.config =
      schematic.groupBoxNodeConfigZ.parse({
        variant: "group_box",
        layout: { type: "row" },
      });
    const before = canvas.positions();
    canvas.straighten("ab");
    expect(canvas.positions()).toEqual(before);
  });

  it("should move nothing outside a group to straighten a line inside it", () => {
    const canvas = new Canvas(
      {
        g: { x: -10, y: -10, ports: {}, group: true },
        a: { x: 0, y: 0, ports: { l: LEFT, r: RIGHT }, parent: "g" },
        b: { x: 200, y: 6, ports: { l: LEFT, r: RIGHT }, parent: "g" },
        c: { x: 400, y: 6, ports: { l: LEFT, r: RIGHT }, parent: "g" },
        d: { x: 600, y: 6, ports: { l: LEFT }, parent: "g" },
        out: { x: -200, y: 0, ports: { r: RIGHT } },
      },
      {
        oa: { from: ["out", "r"], to: ["a", "l"] },
        ab: { from: ["a", "r"], to: ["b", "l"] },
        bc: { from: ["b", "r"], to: ["c", "l"] },
        cd: { from: ["c", "r"], to: ["d", "l"] },
      },
    );
    canvas.straighten("ab");
    expect(canvas.positions()).toMatchObject({
      out: { x: -200, y: 0 },
      a: { x: 0, y: 0 },
      b: { x: 200, y: 0 },
      c: { x: 400, y: 0 },
      d: { x: 600, y: 0 },
    });
  });

  it("should straighten the lines inside a group before the lines that leave it", () => {
    const canvas = new Canvas(
      {
        left: { x: -200, y: 0, ports: { r: RIGHT } },
        g: { x: -10, y: -4, ports: {}, group: true },
        a: { x: 0, y: 6, ports: { l: LEFT, r: RIGHT }, parent: "g" },
        b: { x: 200, y: 12, ports: { l: LEFT, r: RIGHT }, parent: "g" },
        right: { x: 400, y: 0, ports: { l: LEFT } },
      },
      {
        la: { from: ["left", "r"], to: ["a", "l"] },
        ab: { from: ["a", "r"], to: ["b", "l"] },
        br: { from: ["b", "r"], to: ["right", "l"] },
      },
    );
    canvas.straighten("g", "ab");
    for (const line of ["la", "ab", "br"]) expect(canvas.drawn(line)).toHaveLength(2);
  });

  it("should move the symbol with fewer lines", () => {
    const canvas = new Canvas(
      {
        a: A,
        b: { x: 200, y: 12, ports: { l: LEFT, b: BOTTOM } },
        c: { x: 400, y: 200, ports: { l: LEFT } },
      },
      {
        ab: { from: ["a", "r"], to: ["b", "l"] },
        bc: { from: ["b", "b"], to: ["c", "l"] },
      },
    );
    canvas.straighten("ab");
    expect(canvas.positions()).toMatchObject({
      a: { x: 0, y: 12 },
      b: { x: 200, y: 12 },
    });
  });

  it("should count a locked symbol as outside the selection", () => {
    const canvas = new Canvas(
      { a: A, b: { x: 200, y: 30, ports: { l: LEFT }, locked: true } },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    canvas.straighten("b", "ab");
    expect(canvas.positions().a).toEqual({ x: 0, y: 30 });
  });

  it("should not move a whole group over a wide step", () => {
    const canvas = new Canvas(
      {
        a: A,
        g: { x: 190, y: -10, ports: {}, group: true },
        b: { x: 200, y: 24, ports: { l: LEFT }, parent: "g" },
      },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    canvas.straighten("a", "g", "b", "ab");
    expect(canvas.positions().b).toEqual({ x: 200, y: 24 });
  });

  it("should line up a line that touches the box of a symbol beside it", () => {
    const canvas = new Canvas(
      {
        a: A,
        b: { x: 200, y: 6, ports: { l: LEFT } },
        beside: { x: 100, y: 16, ports: {} },
      },
      {
        ab: {
          from: ["a", "r"],
          to: ["b", "l"],
          bends: [
            { x: 120, y: 20 },
            { x: 120, y: 26 },
          ],
        },
      },
    );
    canvas.straighten("ab");
    expect(canvas.drawn("ab")).toHaveLength(2);
  });

  it("should remove a step in a line that turns a corner, and move no symbol", () => {
    const canvas = new Canvas(
      { a: A, b: { x: 200, y: 100, ports: { l: LEFT } } },
      {
        ab: {
          from: ["a", "b"],
          to: ["b", "l"],
          bends: [
            { x: 20, y: 80 },
            { x: 26, y: 80 },
            { x: 26, y: 120 },
          ],
        },
      },
    );
    canvas.straighten("ab");
    expect(canvas.positions()).toEqual({ a: { x: 0, y: 0 }, b: { x: 200, y: 100 } });
    expect(canvas.drawn("ab")).toEqual([
      { x: 20, y: 38 },
      { x: 20, y: 120 },
      { x: 202, y: 120 },
    ]);
  });

  it("should remove a step of two grid steps, and keep a wider one", () => {
    const stepped = (width: number): Canvas =>
      new Canvas(
        { a: A, b: { x: 200, y: 100, ports: { l: LEFT } } },
        {
          ab: {
            from: ["a", "b"],
            to: ["b", "l"],
            bends: [
              { x: 20, y: 80 },
              { x: 20 + width, y: 80 },
              { x: 20 + width, y: 120 },
            ],
          },
        },
      );
    const small = stepped(12);
    small.straighten("ab");
    expect(small.bends("ab")).toEqual([{ x: 20, y: 120 }]);
    expect(stepped(13).straighten("ab")).toBe(0);
  });

  it("should remove a step that brings a line beside another for only a stub", () => {
    const canvas = new Canvas(
      {
        a: A,
        b: { x: 200, y: 100, ports: { l: LEFT } },
        c: { x: -30, y: 70, ports: { b: [40, 40, "bottom"] } },
        d: { x: -30, y: 250, ports: { t: [40, 0, "top"] } },
      },
      {
        ab: {
          from: ["a", "b"],
          to: ["b", "l"],
          bends: [
            { x: 20, y: 80 },
            { x: 26, y: 80 },
            { x: 26, y: 120 },
          ],
        },
        cd: { from: ["c", "b"], to: ["d", "t"], bends: [{ x: 10, y: 180 }] },
      },
    );
    canvas.straighten("ab");
    expect(canvas.bends("ab")).toEqual([{ x: 20, y: 120 }]);
  });

  it("should replace a path dragged before corners existed", () => {
    const canvas = new Canvas(
      { a: A, b: { x: 200, y: 6, ports: { l: LEFT } } },
      {
        ab: {
          from: ["a", "r"],
          to: ["b", "l"],
          segments: [
            { direction: "x", length: 80 },
            { direction: "y", length: 6 },
            { direction: "x", length: 80 },
          ],
        },
      },
    );
    canvas.straighten("b");
    expect(canvas.doc.edges[0].config).toMatchObject({ bends: [], segments: [] });
    expect(canvas.drawn("ab")).toHaveLength(2);
  });

  it("should remove a step beside a line that moves out of the way", () => {
    const canvas = new Canvas(
      {
        a: A,
        b: { x: 200, y: 100, ports: { l: LEFT } },
        c: { x: -28, y: 40, ports: { b: [40, 40, "bottom"] } },
        d: { x: -28, y: 200, ports: { t: [40, 0, "top"], b: [40, 40, "bottom"] } },
        e: { x: -38, y: 300, ports: { t: [40, 0, "top"] }, locked: true },
      },
      {
        ab: {
          from: ["a", "b"],
          to: ["b", "l"],
          bends: [
            { x: 20, y: 80 },
            { x: 26, y: 80 },
            { x: 26, y: 120 },
          ],
        },
        cd: { from: ["c", "b"], to: ["d", "t"], bends: [{ x: 12, y: 140 }] },
        de: { from: ["d", "b"], to: ["e", "t"] },
      },
    );
    canvas.straighten("ab", "d");
    expect(canvas.positions()).toMatchObject({
      c: { x: -38, y: 40 },
      d: { x: -38, y: 200 },
    });
    expect(canvas.drawn("ab")).toEqual([
      { x: 20, y: 38 },
      { x: 20, y: 120 },
      { x: 202, y: 120 },
    ]);
  });

  it("should move the end part of a line onto its port", () => {
    const canvas = new Canvas(
      { a: A, b: { x: 200, y: 100, ports: { l: LEFT } } },
      {
        ab: {
          from: ["a", "b"],
          to: ["b", "l"],
          bends: [
            { x: 20, y: 114 },
            { x: 120, y: 114 },
            { x: 120, y: 120 },
          ],
        },
      },
    );
    canvas.straighten("ab");
    expect(canvas.drawn("ab")).toEqual([
      { x: 20, y: 38 },
      { x: 20, y: 120 },
      { x: 202, y: 120 },
    ]);
  });

  it("should hold a line straight past a symbol that the router steps around", () => {
    const canvas = new Canvas(
      {
        a: A,
        b: { x: 400, y: 0, ports: { l: LEFT } },
        beside: { x: 180, y: 28, ports: {} },
      },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    expect(canvas.drawn("ab").length).toBeGreaterThan(2);
    canvas.straighten("ab");
    expect(canvas.drawn("ab")).toEqual([
      { x: 38, y: 20 },
      { x: 402, y: 20 },
    ]);
    expect(canvas.straighten("ab")).toBe(0);
  });

  describe("a step that a person drew around something", () => {
    const AROUND = [
      { x: 54, y: 20 },
      { x: 54, y: 8 },
      { x: 300, y: 8 },
      { x: 300, y: 20 },
    ];
    const label = (x: number, y: number, height: number) => [
      { box: box.construct({ x, y }, { width: 40, height }), drawing: false },
    ];
    const around = (symbols: Record<string, SymbolInput>): Canvas =>
      new Canvas(
        { a: A, b: { x: 400, y: 0, ports: { l: LEFT } }, ...symbols },
        { ab: { from: ["a", "r"], to: ["b", "l"], bends: AROUND } },
      );

    it("should go when nothing is there", () => {
      const canvas = around({});
      canvas.straighten("ab");
      expect(canvas.drawn("ab")).toHaveLength(2);
    });

    it.each<[string, Record<string, SymbolInput>]>([
      ["a symbol", { c: { x: 180, y: 19, ports: {} } }],
      ["a label", { c: { x: 180, y: 80, ports: {}, keepouts: label(180, 18, 14) } }],
      ["the label of its own symbol", { a: { ...A, keepouts: label(60, 18, 14) } }],
    ])("should stay when it goes around %s", (_, symbols) => {
      const canvas = around(symbols);
      expect(canvas.straighten("ab")).toBe(0);
      expect(canvas.bends("ab")).toEqual(AROUND);
    });

    it("should go when the line runs over the label with the step too", () => {
      const canvas = around({
        c: { x: 180, y: 80, ports: {}, keepouts: label(180, 0, 40) },
      });
      canvas.straighten("ab");
      expect(canvas.drawn("ab")).toHaveLength(2);
    });
  });

  it("should hold a line straight past a line that the router steps away from", () => {
    const canvas = new Canvas(
      {
        a: A,
        b: { x: 400, y: 0, ports: { l: LEFT } },
        c: { x: 60, y: 60, ports: { t: [20, 0, "top"] } },
        d: { x: 300, y: 60, ports: { t: [20, 0, "top"] } },
      },
      {
        ab: { from: ["a", "r"], to: ["b", "l"] },
        cd: {
          from: ["c", "t"],
          to: ["d", "t"],
          bends: [
            { x: 80, y: 34 },
            { x: 320, y: 34 },
          ],
        },
      },
    );
    expect(canvas.drawn("ab").length).toBeGreaterThan(2);
    canvas.straighten("ab");
    expect(canvas.drawn("ab")).toEqual([
      { x: 38, y: 20 },
      { x: 402, y: 20 },
    ]);
  });

  it("should keep a step that takes a line clear of another line", () => {
    const canvas = new Canvas(
      {
        a: { x: 0, y: 0, ports: { r: RIGHT, u: [40, 14, "right"] } },
        b: { x: 400, y: 0, ports: { l: LEFT, u: [0, 14, "left"] } },
      },
      {
        low: { from: ["a", "r"], to: ["b", "l"] },
        high: {
          from: ["a", "u"],
          to: ["b", "u"],
          bends: [
            { x: 54, y: 14 },
            { x: 54, y: 2 },
            { x: 386, y: 2 },
            { x: 386, y: 14 },
          ],
        },
      },
    );
    const before = canvas.drawn("high");
    expect(before.length).toBeGreaterThan(2);
    canvas.straighten("high");
    expect(canvas.drawn("high")).toEqual(before);
  });

  it("should move the free symbol when the other one is locked", () => {
    const canvas = new Canvas(
      { a: A, b: { x: 200, y: 12, ports: { l: LEFT }, locked: true } },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    canvas.straighten("a", "b");
    expect(canvas.positions()).toEqual({ a: { x: 0, y: 12 }, b: { x: 200, y: 12 } });
  });

  it("should do nothing between two locked symbols", () => {
    const canvas = new Canvas(
      {
        a: { ...A, locked: true },
        b: { x: 200, y: 12, ports: { l: LEFT }, locked: true },
      },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    expect(canvas.straighten("ab")).toBe(0);
  });

  it("should do nothing to a line that is straight", () => {
    const canvas = new Canvas(
      { a: A, b: { x: 200, y: 0, ports: { l: LEFT } } },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    expect(canvas.straighten("ab")).toBe(0);
  });
});
