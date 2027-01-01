// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Order } from "@/schematic/order";

interface NodeInput {
  x?: number;
  zIndex?: number;
  parent?: string;
  locked?: boolean;
  variant?: string;
  name?: string;
}

// Each node is a 10 by 10 square at x, so nodes 10 or more apart do not overlap.
const createNode = (
  key: string,
  {
    x = 0,
    zIndex = 0,
    parent,
    locked = false,
    variant = "symbol",
    name = "valve",
  } = {} as NodeInput,
): schematic.Node =>
  schematic.nodeZ.parse({
    key,
    position: { x, y: 0 },
    zIndex,
    locked,
    parent,
    config:
      variant === "symbol"
        ? { variant, spec: { type: "builtin", name } }
        : variant === "group_box"
          ? { variant, name: "" }
          : { variant },
  });

const createLine = (key: string, zIndex = 0): schematic.Edge =>
  schematic.edgeZ.parse({
    key,
    source: { node: "a", param: "1" },
    target: { node: "b", param: "2" },
    zIndex,
    config: { variant: "pipe" },
  });

const createDoc = (
  nodes: schematic.Node[],
  edges: schematic.Edge[] = [],
): schematic.Schematic => schematic.schematicZ.parse({ name: "doc", nodes, edges });

const rectOf =
  (doc: schematic.Schematic) =>
  (key: string): box.Box => {
    const n = doc.nodes.find((m) => m.key === key);
    if (n == null) throw new Error(`no node ${key}`);
    return box.construct(n.position, { width: 10, height: 10 });
  };

const LINES = "|";

// drawOrder returns the symbols from the bottom up, as they draw, with LINES between
// the symbols under the lines and the symbols over them.
const drawOrder = (doc: schematic.Schematic): string[] => {
  const sorted = doc.nodes
    .map((n, i) => ({ n, i }))
    .filter(({ n }) => n.config.variant !== "group_box")
    .sort((a, b) => a.n.zIndex - b.n.zIndex || a.i - b.i)
    .map(({ n }) => n);
  return [
    ...sorted.filter((n) => n.zIndex < 0).map((n) => n.key),
    LINES,
    ...sorted.filter((n) => n.zIndex >= 0).map((n) => n.key),
  ];
};

// rankOrder returns the lines from the lowest rank up, with lines of one rank joined.
const rankOrder = (doc: schematic.Schematic): string[] => {
  const ranks = [...new Set(doc.edges.map((e) => e.zIndex))].sort((a, b) => a - b);
  return ranks.map((r) =>
    doc.edges
      .filter((e) => e.zIndex === r)
      .map((e) => e.key)
      .sort()
      .join(""),
  );
};

const apply = (doc: schematic.Schematic, actions: schematic.Action[]) =>
  schematic.reduceAll(doc, actions).next;

const order = (doc: schematic.Schematic, keys: string[], step: Order.Step) => {
  const actions = Order.actions({ doc, keys, step, rectOf: rectOf(doc) });
  return { actions, next: apply(doc, actions) };
};

const writtenKeys = (actions: schematic.Action[]): string[] =>
  actions.map((a) => {
    if (a.type !== "set") throw new Error(`unexpected ${a.type}`);
    return a.set.path[1];
  });

describe("Order", () => {
  describe("symbols", () => {
    // a and b overlap, c stands alone, and d overlaps a and b.
    const doc = createDoc([
      createNode("a", { x: 0, zIndex: 16 }),
      createNode("b", { x: 5, zIndex: 32 }),
      createNode("c", { x: 50, zIndex: 48 }),
      createNode("d", { x: 5, zIndex: 64 }),
    ]);

    it("should move the selection to the front and write only its level", () => {
      const { actions, next } = order(doc, ["a"], "front");
      expect(drawOrder(next)).toEqual([LINES, "b", "c", "d", "a"]);
      expect(writtenKeys(actions)).toEqual(["a"]);
    });

    it("should move the selection to the back, under the lines", () => {
      const { next } = order(doc, ["d"], "back");
      expect(drawOrder(next)).toEqual(["d", LINES, "a", "b", "c"]);
      expect(next.nodes.find((n) => n.key === "d")?.zIndex).toBeLessThanOrEqual(-2);
    });

    it("should move one step past the next symbol that overlaps", () => {
      const { actions, next } = order(doc, ["a"], "forward");
      expect(drawOrder(next)).toEqual([LINES, "b", "a", "c", "d"]);
      expect(writtenKeys(actions)).toEqual(["a"]);
    });

    it("should pass symbols that do not overlap in one step", () => {
      const { next } = order(doc, ["b"], "forward");
      expect(drawOrder(next)).toEqual([LINES, "a", "c", "d", "b"]);
    });

    it("should move one step back past the next symbol that overlaps", () => {
      const { next } = order(doc, ["d"], "backward");
      expect(drawOrder(next)).toEqual([LINES, "a", "d", "b", "c"]);
    });

    it("should pass under the lines in one step from the bottom", () => {
      const { next } = order(doc, ["a"], "backward");
      expect(drawOrder(next)).toEqual(["a", LINES, "b", "c", "d"]);
    });

    it("should pass over the lines in one step from under them", () => {
      const under = createDoc([
        createNode("a", { zIndex: -16 }),
        createNode("b", { x: 50, zIndex: 16 }),
      ]);
      const { next } = order(under, ["a"], "forward");
      expect(drawOrder(next)).toEqual([LINES, "a", "b"]);
    });

    it("should return no actions when nothing overlaps", () => {
      expect(order(doc, ["c"], "forward").actions).toEqual([]);
    });

    it("should return no actions when the selection is already in front", () => {
      expect(order(doc, ["d"], "front").actions).toEqual([]);
    });

    it("should keep the order of several selected symbols", () => {
      const { next } = order(doc, ["a", "c"], "front");
      expect(drawOrder(next)).toEqual([LINES, "b", "d", "a", "c"]);
    });

    it("should pass a whole group in one step", () => {
      const grouped = createDoc([
        createNode("a", { zIndex: 16 }),
        createNode("g", { variant: "group_box", zIndex: -1 }),
        createNode("m1", { x: 5, zIndex: 32, parent: "g" }),
        createNode("x", { x: 100, zIndex: 48 }),
        createNode("m2", { x: 100, zIndex: 64, parent: "g" }),
      ]);
      const { next } = order(grouped, ["a"], "forward");
      expect(drawOrder(next)).toEqual([LINES, "m1", "x", "m2", "a"]);
    });

    it("should move the members of a selected group and leave its box at its level", () => {
      const grouped = createDoc([
        createNode("g", { variant: "group_box", zIndex: -1 }),
        createNode("m1", { zIndex: 16, parent: "g" }),
        createNode("a", { zIndex: 32 }),
      ]);
      const { actions, next } = order(grouped, ["g"], "front");
      expect(drawOrder(next)).toEqual([LINES, "a", "m1"]);
      expect(writtenKeys(actions)).toEqual(["m1"]);
      expect(next.nodes.find((n) => n.key === "g")?.zIndex).toEqual(-1);
    });

    it("should not move a locked symbol", () => {
      const locked = createDoc([
        createNode("a", { zIndex: 16, locked: true }),
        createNode("b", { zIndex: 32 }),
      ]);
      expect(order(locked, ["a"], "front").actions).toEqual([]);
    });

    it("should not move the members of a locked group", () => {
      const locked = createDoc([
        createNode("g", { variant: "group_box", zIndex: -1, locked: true }),
        createNode("m1", { zIndex: 16, parent: "g" }),
        createNode("a", { zIndex: 32 }),
      ]);
      expect(order(locked, ["g", "m1"], "front").actions).toEqual([]);
    });

    it("should leave junctions out of the stack", () => {
      const withJunction = createDoc([
        createNode("j", { name: "cross_junction", zIndex: 0 }),
        createNode("a", { zIndex: 16 }),
      ]);
      expect(order(withJunction, ["j"], "back").actions).toEqual([]);
    });

    it("should write only the moved symbol when its neighbors leave a gap", () => {
      const { actions } = order(doc, ["d"], "backward");
      expect(writtenKeys(actions)).toEqual(["d"]);
    });

    it("should give tied symbols room once, and write no symbol under the move", () => {
      // Old schematics hold every symbol at 0. They draw in the order of the nodes.
      const old = createDoc([
        createNode("a"),
        createNode("b", { x: 50 }),
        createNode("c"),
        createNode("d", { x: 50 }),
      ]);
      const { actions, next } = order(old, ["a"], "forward");
      expect(drawOrder(next)).toEqual([LINES, "b", "c", "a", "d"]);
      expect(writtenKeys(actions).sort()).toEqual(["a", "d"]);
      const again = order(next, ["b"], "front");
      expect(writtenKeys(again.actions)).toEqual(["b"]);
    });
  });

  describe("lines", () => {
    const doc = createDoc(
      [createNode("a"), createNode("b", { x: 50 })],
      [createLine("p"), createLine("q"), createLine("r", 16)],
    );

    it("should rank a line over every other line", () => {
      const { actions, next } = order(doc, ["p"], "front");
      expect(rankOrder(next)).toEqual(["q", "r", "p"]);
      expect(writtenKeys(actions)).toEqual(["p"]);
    });

    it("should rank a line under every other line", () => {
      const { next } = order(doc, ["r"], "back");
      expect(rankOrder(next)).toEqual(["r", "pq"]);
    });

    it("should pass the lines of its own rank in one step forward", () => {
      const { next } = order(doc, ["p"], "forward");
      expect(rankOrder(next)).toEqual(["q", "p", "r"]);
    });

    it("should pass the next rank in one step backward", () => {
      const { next } = order(doc, ["r"], "backward");
      expect(rankOrder(next)).toEqual(["r", "pq"]);
    });

    it("should keep two selected lines of one rank tied", () => {
      const { next } = order(doc, ["p", "q"], "front");
      expect(rankOrder(next)).toEqual(["r", "pq"]);
    });

    it("should return no actions for a line already in front", () => {
      expect(order(doc, ["r"], "front").actions).toEqual([]);
    });

    it("should return no actions when no other line exists", () => {
      const alone = createDoc([createNode("a"), createNode("b")], [createLine("p")]);
      expect(order(alone, ["p"], "front").actions).toEqual([]);
    });

    it("should make room between two neighbor ranks", () => {
      const tight = createDoc(
        [createNode("a"), createNode("b")],
        [createLine("p", 0), createLine("q", 1), createLine("r", 2)],
      );
      const { next } = order(tight, ["p"], "forward");
      expect(rankOrder(next)).toEqual(["q", "p", "r"]);
    });
  });

  describe("stackNew", () => {
    const land = (doc: schematic.Schematic, nodes: schematic.Node[]) => {
      const actions = Order.stackNew(
        doc,
        nodes.map((node) => schematic.setNode({ node })),
      );
      return { actions, next: apply(doc, actions) };
    };

    it("should land a new symbol on top", () => {
      const doc = createDoc([createNode("a", { zIndex: 16 })]);
      const { actions, next } = land(doc, [createNode("n", { zIndex: -40 })]);
      expect(drawOrder(next)).toEqual([LINES, "a", "n"]);
      expect(actions).toHaveLength(1);
    });

    it("should land a vessel under the valves", () => {
      const doc = createDoc([
        createNode("t", { variant: "tank", zIndex: 16 }),
        createNode("v", { zIndex: 32 }),
      ]);
      const { next } = land(doc, [createNode("t2", { variant: "tank" })]);
      expect(drawOrder(next)).toEqual([LINES, "t", "t2", "v"]);
    });

    it("should keep the order of pasted symbols", () => {
      const doc = createDoc([createNode("a", { zIndex: 16 })]);
      const { next } = land(doc, [
        createNode("n2", { zIndex: 64 }),
        createNode("n1", { zIndex: 32 }),
      ]);
      expect(drawOrder(next)).toEqual([LINES, "a", "n1", "n2"]);
    });

    it("should keep the level of a new group box and a new junction", () => {
      const doc = createDoc([createNode("a", { zIndex: 16 })]);
      const { next } = land(doc, [
        createNode("g", { variant: "group_box", zIndex: -1 }),
        createNode("j", { name: "cross_junction", zIndex: 0 }),
      ]);
      expect(next.nodes.find((n) => n.key === "g")?.zIndex).toEqual(-1);
      expect(next.nodes.find((n) => n.key === "j")?.zIndex).toEqual(0);
    });

    it("should give room to old symbols once, and write only those over the new one", () => {
      const doc = createDoc([
        createNode("t", { variant: "tank" }),
        createNode("v"),
        createNode("t2", { variant: "tank" }),
      ]);
      // t2 is the highest vessel, so a new tank lands over it, on top.
      const top = land(doc, [createNode("t3", { variant: "tank" })]);
      expect(top.actions).toHaveLength(1);
      const under = land(
        createDoc([
          createNode("t", { variant: "tank" }),
          createNode("v"),
          createNode("v2"),
        ]),
        [createNode("t3", { variant: "tank" })],
      );
      expect(drawOrder(under.next)).toEqual([LINES, "t", "t3", "v", "v2"]);
      const written = under.actions.flatMap((a) =>
        a.type === "set" ? [a.set.path[1]] : [],
      );
      expect(written.sort()).toEqual(["v", "v2"]);
    });

    it("should leave actions that add no symbol alone", () => {
      const doc = createDoc([createNode("a")]);
      const actions = [
        schematic.setNodePosition({ key: "a", position: { x: 5, y: 5 } }),
      ];
      expect(Order.stackNew(doc, actions)).toBe(actions);
    });
  });

  describe("stackOf", () => {
    it("should list the symbols from the bottom up with the lines between", () => {
      const doc = createDoc([
        createNode("a", { zIndex: 16 }),
        createNode("b", { zIndex: -16 }),
        createNode("g", { variant: "group_box", zIndex: -1 }),
        createNode("j", { name: "cross_junction" }),
        createNode("c", { zIndex: 16 }),
      ]);
      expect(Order.stackOf(doc.nodes)).toEqual(["b", Order.LINES_LAYER, "a", "c"]);
    });
  });

  describe("restack", () => {
    const doc = createDoc([
      createNode("a", { zIndex: 16 }),
      createNode("b", { zIndex: 32 }),
      createNode("c", { zIndex: 48 }),
    ]);

    it("should write only the moved symbol when its neighbors leave room", () => {
      const actions = Order.restack({
        nodes: doc.nodes,
        stack: [Order.LINES_LAYER, "a", "c", "b"],
        moved: new Set(["c"]),
      });
      expect(writtenKeys(actions)).toEqual(["c"]);
      expect(drawOrder(apply(doc, actions))).toEqual([LINES, "a", "c", "b"]);
    });

    it("should move a symbol under the lines", () => {
      const actions = Order.restack({
        nodes: doc.nodes,
        stack: ["b", Order.LINES_LAYER, "a", "c"],
        moved: new Set(["b"]),
      });
      const next = apply(doc, actions);
      expect(drawOrder(next)).toEqual(["b", LINES, "a", "c"]);
      expect(next.nodes.find((n) => n.key === "b")?.zIndex).toBeLessThanOrEqual(-2);
    });
  });

  describe("appliesTo", () => {
    it("should apply to a symbol and a line, and not to a junction or a group box", () => {
      const configs = [
        createNode("a").config,
        createLine("l").config,
        createNode("j", { name: "cross_junction" }).config,
        createNode("g", { variant: "group_box" }).config,
      ];
      expect(configs.map(Order.appliesTo)).toEqual([true, true, false, false]);
    });
  });
});
