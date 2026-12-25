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
      edges: Object.entries(lines).map(([key, { from, to, bends = [] }]) => ({
        key,
        source: { node: from[0], param: from[1] },
        target: { node: to[0], param: to[1] },
        config: { variant: "pipe", bends },
      })),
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
        variant: "pipe",
        bends: "bends" in config ? config.bends : [],
        segments: [],
        strokeWidth: 2,
        tubular: true,
        width: Edge.Lines.tubeWidth(2),
      })),
      cache: Edge.Route.createCache(),
    });
  }

  straighten(...keys: string[]): number {
    const actions = Straighten.actions({
      doc: this.doc,
      keys,
      portsOf: (key) => this.portsOf(key),
      boxOf: (key) => this.boxOf(key),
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

  it("should keep the lines that leave a group straight while it straightens one inside", () => {
    const canvas = new Canvas(
      {
        g: { x: -10, y: -10, ports: {}, group: true },
        a: { x: 0, y: 0, ports: { l: LEFT, r: RIGHT }, parent: "g" },
        b: { x: 200, y: 6, ports: { l: LEFT }, parent: "g" },
        out: { x: -200, y: 0, ports: { r: RIGHT } },
      },
      {
        oa: { from: ["out", "r"], to: ["a", "l"] },
        ab: { from: ["a", "r"], to: ["b", "l"] },
      },
    );
    canvas.straighten("ab");
    expect(canvas.positions()).toMatchObject({
      a: { x: 0, y: 0 },
      b: { x: 200, y: 0 },
      out: { x: -200, y: 0 },
    });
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

  it("should keep a step that takes a line around a symbol", () => {
    const canvas = new Canvas(
      {
        a: A,
        b: { x: 400, y: 0, ports: { l: LEFT } },
        between: { x: 180, y: 19, ports: {} },
      },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    const before = canvas.drawn("ab");
    canvas.straighten("ab");
    expect(canvas.drawn("ab")).toEqual(before);
  });

  it("should keep a step that takes a line around a label", () => {
    const canvas = new Canvas(
      {
        a: A,
        b: { x: 400, y: 0, ports: { l: LEFT } },
        between: {
          x: 180,
          y: 80,
          ports: {},
          keepouts: [
            {
              box: box.construct({ x: 180, y: 18 }, { width: 40, height: 14 }),
              drawing: false,
            },
          ],
        },
      },
      { ab: { from: ["a", "r"], to: ["b", "l"] } },
    );
    const before = canvas.drawn("ab");
    canvas.straighten("ab");
    expect(canvas.drawn("ab")).toEqual(before);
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
