// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box, type direction, type location, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Group } from "@/schematic/group";
import { Mirror } from "@/schematic/mirror";

// A check valve, 100 by 60: an inlet left of center, an outlet at the right edge, and a
// port on top.
const SIZE = { width: 100, height: 60 };
const PORTS: Mirror.Port[] = [
  { key: "1", at: { x: 8, y: 30 } },
  { key: "2", at: { x: 97, y: 30 } },
  { key: "3", at: { x: 50, y: 0 } },
];
const PADDING = 20;
const TOP_PADDING = 40;

interface NodeInput {
  x?: number;
  orientation?: location.Outer;
  mirrored?: boolean;
  parent?: string;
  locked?: boolean;
  variant?: string;
  name?: string;
}

const createNode = (
  key: string,
  {
    x = 0,
    orientation = "left",
    mirrored = false,
    parent,
    locked = false,
    variant = "symbol",
    name = "valve",
  } = {} as NodeInput,
): schematic.Node =>
  schematic.nodeZ.parse({
    key,
    position: { x, y: 0 },
    parent,
    locked,
    config:
      variant === "symbol"
        ? { variant, spec: { type: "builtin", name }, orientation, mirrored }
        : variant === "group_box"
          ? { variant, name: "" }
          : { variant },
  });

// createGroup returns a group box that fits around its members, and the members.
const createGroup = (
  key: string,
  members: Array<[string, number]>,
  locked = false,
): schematic.Node[] => {
  const x = Math.min(...members.map(([, mx]) => mx));
  return [
    schematic.nodeZ.parse({
      key,
      position: { x: x - PADDING, y: -TOP_PADDING },
      zIndex: -1,
      locked,
      config: { variant: "group_box", name: "" },
    }),
    ...members.map(([m, mx]) => createNode(m, { x: mx, parent: key })),
  ];
};

const createLine = (
  key: string,
  [sourceNode, sourceParam]: [string, string],
  [targetNode, targetParam]: [string, string],
): schematic.Edge =>
  schematic.edgeZ.parse({
    key,
    source: { node: sourceNode, param: sourceParam },
    target: { node: targetNode, param: targetParam },
    config: { variant: "pipe" },
  });

const createDoc = (
  nodes: schematic.Node[],
  edges: schematic.Edge[] = [],
): schematic.Schematic => schematic.schematicZ.parse({ name: "doc", nodes, edges });

// drawnOf draws each symbol as the check valve, and each group box around its members.
const drawnOf =
  (doc: schematic.Schematic) =>
  (key: string): Mirror.Drawn => {
    const n = doc.nodes.find((m) => m.key === key);
    if (n == null) throw new Error(`no node ${key}`);
    if (n.config.variant !== "group_box")
      return {
        box: box.construct(n.position, SIZE),
        ports: PORTS.map((p) => ({ key: p.key, at: xy.translate(n.position, p.at) })),
      };
    const members = doc.nodes.filter((m) => m.parent === key);
    const right = Math.max(...members.map((m) => m.position.x + SIZE.width));
    const bottom = Math.max(...members.map((m) => m.position.y + SIZE.height));
    return {
      box: box.construct(n.position, {
        width: right + PADDING - n.position.x,
        height: bottom + PADDING - n.position.y,
      }),
      ports: [],
    };
  };

const flip = (doc: schematic.Schematic, keys: string[], dir: direction.Direction) => {
  const actions = Mirror.actions({ doc, keys, dir, drawnOf: drawnOf(doc) });
  return { actions, next: schematic.reduceAll(doc, actions).next };
};

const nodeOf = (doc: schematic.Schematic, key: string): schematic.Node => {
  const n = doc.nodes.find((m) => m.key === key);
  if (n == null) throw new Error(`no node ${key}`);
  return n;
};

const symbolOf = (
  doc: schematic.Schematic,
  key: string,
): schematic.SymbolNodeConfig => {
  const { config } = nodeOf(doc, key);
  if (config.variant !== "symbol") throw new Error(`${key} is not a symbol`);
  return config;
};

const ends = (doc: schematic.Schematic): string[] =>
  doc.edges.map(
    (e) => `${e.source.node}:${e.source.param}>${e.target.node}:${e.target.param}`,
  );

describe("Mirror", () => {
  describe("actions", () => {
    it("should draw one symbol mirrored and keep its orientation along the flip", () => {
      const doc = createDoc([createNode("a", { x: 40 })]);
      const { next } = flip(doc, ["a"], "x");
      expect(symbolOf(next, "a")).toMatchObject({
        mirrored: true,
        orientation: "left",
      });
      expect(nodeOf(next, "a").position).toEqual({ x: 40, y: 0 });
    });

    it("should turn a symbol that runs across the flip", () => {
      const doc = createDoc([
        createNode("a", { orientation: "top" }),
        createNode("b", { x: 200, orientation: "right" }),
      ]);
      expect(symbolOf(flip(doc, ["a"], "x").next, "a")).toMatchObject({
        mirrored: true,
        orientation: "bottom",
      });
      expect(symbolOf(flip(doc, ["b"], "y").next, "b")).toMatchObject({
        mirrored: true,
        orientation: "left",
      });
    });

    it("should draw a mirrored symbol the right way again", () => {
      const doc = createDoc([createNode("a", { orientation: "top", mirrored: true })]);
      expect(symbolOf(flip(doc, ["a"], "x").next, "a")).toMatchObject({
        mirrored: false,
        orientation: "bottom",
      });
    });

    it("should move the lines of one symbol to the ports that trade places", () => {
      const doc = createDoc(
        [
          createNode("a", { x: 200 }),
          createNode("b", { x: 400 }),
          createNode("c"),
          createNode("d", { x: 200 }),
        ],
        [
          createLine("in", ["c", "2"], ["a", "1"]),
          createLine("out", ["a", "2"], ["b", "1"]),
          createLine("up", ["a", "3"], ["d", "1"]),
        ],
      );
      const { actions, next } = flip(doc, ["a"], "x");
      expect(ends(next).sort()).toEqual(["a:1>b:1", "a:3>d:1", "c:2>a:2"]);
      expect(actions.some((a) => a.type === "set_node_position")).toBe(false);
    });

    it("should keep each line on a port that no port trades places with", () => {
      // Across the horizontal axis, the side ports land on themselves, and no port sits
      // within reach of where the top port lands.
      const doc = createDoc(
        [createNode("a", { x: 200 }), createNode("b", { x: 400 }), createNode("c")],
        [
          createLine("in", ["c", "2"], ["a", "1"]),
          createLine("up", ["a", "3"], ["b", "1"]),
        ],
      );
      const { next } = flip(doc, ["a"], "y");
      expect(symbolOf(next, "a").mirrored).toBe(true);
      expect(ends(next).sort()).toEqual(["a:3>b:1", "c:2>a:1"]);
    });

    it("should trade the places of two symbols and keep their lines", () => {
      const doc = createDoc(
        [createNode("a"), createNode("b", { x: 300 })],
        [createLine("ab", ["a", "2"], ["b", "1"])],
      );
      const { next } = flip(doc, ["a", "b"], "x");
      expect(nodeOf(next, "a").position).toEqual({ x: 300, y: 0 });
      expect(nodeOf(next, "b").position).toEqual({ x: 0, y: 0 });
      expect(symbolOf(next, "a").mirrored).toBe(true);
      expect(symbolOf(next, "b").mirrored).toBe(true);
      expect(ends(next)).toEqual(["a:2>b:1"]);
    });

    it("should move a group box to stay around its members", () => {
      const doc = createDoc([
        ...createGroup("g", [
          ["m1", 0],
          ["m2", 200],
        ]),
        createNode("s", { x: 400 }),
      ]);
      const { actions } = flip(doc, ["g", "m1", "m2", "s"], "x");
      // The group's move carries no member, since each member moves itself.
      const next = schematic.reduceAll(doc, Group.fanOutMoves(doc, actions)).next;
      expect(nodeOf(next, "g").position).toEqual({ x: 180, y: -TOP_PADDING });
      expect(nodeOf(next, "m1").position).toEqual({ x: 400, y: 0 });
      expect(nodeOf(next, "m2").position).toEqual({ x: 200, y: 0 });
      expect(nodeOf(next, "s").position).toEqual({ x: 0, y: 0 });
    });

    it("should hold a locked member in place when its group box moves", () => {
      const [g, m1] = createGroup("g", [["m1", 0]]);
      const doc = createDoc([
        g,
        m1,
        createNode("m2", { x: 200, parent: "g", locked: true }),
        createNode("s", { x: 400 }),
      ]);
      const { actions } = flip(doc, ["g", "m1", "m2", "s"], "x");
      const next = schematic.reduceAll(doc, Group.fanOutMoves(doc, actions)).next;
      expect(nodeOf(next, "g").position).toEqual({ x: 180, y: -TOP_PADDING });
      expect(nodeOf(next, "m1").position).toEqual({ x: 400, y: 0 });
      expect(nodeOf(next, "m2").position).toEqual({ x: 200, y: 0 });
      expect(symbolOf(next, "m2").mirrored).toBe(false);
    });

    it("should flip the members of a group alone in place of each other", () => {
      const doc = createDoc(
        createGroup("g", [
          ["m1", 0],
          ["m2", 200],
        ]),
      );
      const { next } = flip(doc, ["g", "m1", "m2"], "x");
      expect(nodeOf(next, "g").position).toEqual({ x: -PADDING, y: -TOP_PADDING });
      expect(nodeOf(next, "m1").position).toEqual({ x: 200, y: 0 });
      expect(nodeOf(next, "m2").position).toEqual({ x: 0, y: 0 });
    });

    it("should not flip a locked symbol", () => {
      const doc = createDoc([createNode("a", { locked: true })]);
      expect(flip(doc, ["a"], "x").actions).toEqual([]);
    });

    it("should not flip the members of a locked group", () => {
      const doc = createDoc(createGroup("g", [["m", 0]], true));
      expect(flip(doc, ["g", "m"], "x").actions).toEqual([]);
    });

    it("should flip nothing when no symbol in the selection draws mirrored", () => {
      const doc = createDoc([
        createNode("j", { name: "cross_junction" }),
        createNode("t", { x: 200, variant: "value" }),
      ]);
      expect(flip(doc, ["j", "t"], "x").actions).toEqual([]);
    });

    it("should move a value display with the symbols but not draw it mirrored", () => {
      const doc = createDoc([
        createNode("a"),
        createNode("t", { x: 300, variant: "value" }),
      ]);
      const { next } = flip(doc, ["a", "t"], "x");
      expect(nodeOf(next, "t").position).toEqual({ x: 0, y: 0 });
      expect(nodeOf(next, "t").config).toEqual(nodeOf(doc, "t").config);
      expect(symbolOf(next, "a").mirrored).toBe(true);
    });
  });

  describe("appliesTo", () => {
    it("should apply to a symbol and not to a junction, a group box, or a line", () => {
      const configs = [
        createNode("a").config,
        createNode("j", { name: "cross_junction" }).config,
        createNode("g", { variant: "group_box" }).config,
        createLine("l", ["a", "1"], ["j", "1"]).config,
      ];
      expect(configs.map(Mirror.appliesTo)).toEqual([true, false, false, false]);
    });
  });
});
