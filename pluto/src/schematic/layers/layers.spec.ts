// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Group } from "@/schematic/group";
import { Layers } from "@/schematic/layers";
import { Node } from "@/schematic/node";

const { LINES } = Layers;

interface SymbolInput {
  zIndex?: number;
  parent?: string;
  x?: number;
  name?: string;
  builtin?: string;
}

const createSymbol = (
  key: string,
  { zIndex = 0, parent, x = 0, name = "", builtin = "valve" }: SymbolInput = {},
): schematic.Node =>
  schematic.nodeZ.parse({
    key,
    position: { x, y: 0 },
    zIndex,
    parent,
    name,
    config: { variant: "symbol", spec: { type: "builtin", name: builtin } },
  });

const createGroup = (key: string, parent?: string, name = ""): schematic.Node =>
  schematic.nodeZ.parse({
    key,
    position: { x: 0, y: 0 },
    zIndex: -1,
    parent,
    name,
    config: { variant: Node.GroupBox.VARIANT },
  });

const createContainer = (key: string, name = "", parent?: string): schematic.Node =>
  schematic.nodeZ.parse({
    key,
    position: { x: 0, y: 0 },
    zIndex: -1,
    parent,
    name,
    config: {
      variant: Node.GroupBox.VARIANT,
      wall: {
        kind: "sealed",
        outline: { type: "builtin", name: "outline_can" },
        dimensions: { width: 200, height: 100 },
      },
    },
  });

const createLine = (
  key: string,
  source = "a",
  target = "b",
  zIndex = 0,
): schematic.Edge =>
  schematic.edgeZ.parse({
    key,
    source: { node: source, param: "1" },
    target: { node: target, param: "2" },
    zIndex,
    config: { variant: "pipe" },
  });

const createDoc = (
  nodes: schematic.Node[],
  edges: schematic.Edge[] = [createLine("p")],
): schematic.Schematic => schematic.schematicZ.parse({ name: "doc", nodes, edges });

const treeOf = (doc: schematic.Schematic) => Layers.build(doc).tree;

const itemOf = (doc: schematic.Schematic, key: string) =>
  Layers.build(doc).items.find((i) => i.key === key);

// drop applies a move the way a dispatch does, with the boxes refit after it.
const drop = (doc: schematic.Schematic, params: Omit<Layers.MoveParams, "nodes">) => {
  const actions = Layers.move({ nodes: doc.nodes, ...params });
  return {
    actions,
    next: schematic.reduceAll(doc, Group.refitBoxes(doc, actions)).next,
  };
};

const writtenZ = (actions: schematic.Action[]): string[] =>
  actions.flatMap((a) =>
    a.type === "set" && a.set.path[2] === "zIndex" ? [a.set.path[1]] : [],
  );

describe("Layers", () => {
  describe("build", () => {
    it("should list a line in the group that holds both its ends, after the members", () => {
      const doc = createDoc([
        createGroup("g"),
        createSymbol("a", { parent: "g" }),
        createSymbol("b", { zIndex: 1, parent: "g" }),
      ]);
      expect(treeOf(doc)).toEqual([
        {
          key: "g",
          children: [
            { key: "b" },
            { key: "a" },
            { key: "lines:g", children: [{ key: "p" }] },
          ],
        },
      ]);
      expect(itemOf(doc, "lines:g")).toMatchObject({ kind: "lines", lines: ["p"] });
    });

    it("should list a line that joins two groups at the top level", () => {
      const doc = createDoc([
        createGroup("g"),
        createGroup("h"),
        createSymbol("a", { parent: "g" }),
        createSymbol("b", { zIndex: 1, parent: "h" }),
      ]);
      expect(treeOf(doc)).toEqual([
        { key: "h", children: [{ key: "b" }] },
        { key: "g", children: [{ key: "a" }] },
        { key: LINES, children: [{ key: "p" }] },
      ]);
    });

    it("should list the stack top first, with the lines where they draw", () => {
      const doc = createDoc([
        createSymbol("a"),
        createSymbol("b", { zIndex: 1 }),
        createSymbol("c", { zIndex: -2 }),
      ]);
      expect(treeOf(doc)).toEqual([
        { key: "b" },
        { key: "a" },
        { key: LINES, children: [{ key: "p" }] },
        { key: "c" },
      ]);
    });

    it("should place a group at its topmost member", () => {
      const doc = createDoc([
        createGroup("g"),
        createSymbol("a", { parent: "g" }),
        createSymbol("b", { zIndex: 1 }),
        createSymbol("c", { zIndex: 2, parent: "g" }),
      ]);
      expect(treeOf(doc)).toEqual([
        { key: "g", children: [{ key: "c" }, { key: "a" }] },
        { key: "b" },
        { key: LINES, children: [{ key: "p" }] },
      ]);
    });

    it("should list the lines top first", () => {
      const doc = createDoc(
        [createSymbol("a"), createSymbol("b")],
        [
          createLine("l1", "a", "b", 0),
          createLine("l2", "a", "b", 5),
          createLine("l3"),
        ],
      );
      expect(treeOf(doc)).toContainEqual({
        key: LINES,
        children: [{ key: "l2" }, { key: "l3" }, { key: "l1" }],
      });
    });

    it("should list a group that holds only junctions, with the lines it holds", () => {
      const doc = createDoc(
        [
          createSymbol("a"),
          createGroup("g"),
          createSymbol("j1", { parent: "g", builtin: "cross_junction" }),
          createSymbol("j2", { parent: "g", builtin: "cross_junction" }),
        ],
        [createLine("p", "j1", "j2")],
      );
      expect(treeOf(doc)).toEqual([
        { key: "a" },
        { key: "g", children: [{ key: "lines:g", children: [{ key: "p" }] }] },
      ]);
    });

    it("should list an empty group", () => {
      const doc = createDoc([createGroup("g")], []);
      expect(treeOf(doc)).toEqual([{ key: "g", children: [] }]);
    });

    it("should name a symbol by its name, or by its kind when it has none", () => {
      const doc = createDoc([createSymbol("a", { name: "Inlet" }), createSymbol("b")]);
      expect(itemOf(doc, "a")?.name).toEqual("Inlet");
      expect(itemOf(doc, "b")?.name).toEqual(Node.builtinLabel("valve"));
    });

    it("should name a group by its name, or Group when it has none", () => {
      const doc = createDoc([createGroup("g"), createGroup("h", undefined, "Feed")]);
      expect(itemOf(doc, "g")).toMatchObject({ kind: "group", name: "Group" });
      expect(itemOf(doc, "h")?.name).toEqual("Feed");
    });

    it("should name a container by its name, or Container when it has none", () => {
      const doc = createDoc([createContainer("c"), createContainer("d", "Chamber")]);
      expect(itemOf(doc, "c")).toMatchObject({ kind: "group", name: "Container" });
      expect(itemOf(doc, "d")?.name).toEqual("Chamber");
    });

    it("should name a line by its ends, or by its kind when an end is unknown", () => {
      const doc = createDoc(
        [createSymbol("a", { name: "Tank" }), createSymbol("b", { name: "Pump" })],
        [createLine("p"), createLine("q", "a", "gone")],
      );
      expect(itemOf(doc, "p")).toMatchObject({ name: "Tank to Pump", variant: "pipe" });
      expect(itemOf(doc, "q")?.name).toEqual("Pipe");
    });

    it("should name a line by its name when it has one", () => {
      const line = { ...createLine("p"), name: "LOX feed" };
      const doc = createDoc([createSymbol("a"), createSymbol("b")], [line]);
      expect(itemOf(doc, "p")?.name).toEqual("LOX feed");
    });

    it("should show the lock of a symbol or group", () => {
      const doc = createDoc([
        { ...createSymbol("a"), locked: true },
        createSymbol("b"),
      ]);
      expect(itemOf(doc, "a")?.locked).toBe(true);
      expect(itemOf(doc, "b")?.locked).toBe(false);
    });
  });

  describe("move", () => {
    const doc = createDoc([
      createGroup("g"),
      createSymbol("a", { zIndex: 16, parent: "g", x: 10 }),
      createSymbol("b", { zIndex: 32, x: 50 }),
      createSymbol("c", { zIndex: 48, parent: "g", x: 30 }),
    ]);

    it("should move a symbol over a group and write only its z_index", () => {
      const { actions, next } = drop(doc, {
        moving: ["b"],
        target: "g",
        zone: "before",
      });
      expect(treeOf(next)[0]).toEqual({ key: "b" });
      expect(writtenZ(actions)).toEqual(["b"]);
    });

    it("should join a group when dropped between its members", () => {
      const { next } = drop(doc, { moving: ["b"], target: "a", zone: "before" });
      expect(next.nodes.find((n) => n.key === "b")?.parent).toBe("g");
      expect(treeOf(next)).toEqual([
        {
          key: "g",
          children: [
            { key: "c" },
            { key: "b" },
            { key: "a" },
            { key: "lines:g", children: [{ key: "p" }] },
          ],
        },
      ]);
    });

    it("should move a symbol into a group, on top of its members", () => {
      const { next } = drop(doc, { moving: ["b"], target: "g", zone: "inside" });
      expect(treeOf(next)).toEqual([
        {
          key: "g",
          children: [
            { key: "b" },
            { key: "c" },
            { key: "a" },
            { key: "lines:g", children: [{ key: "p" }] },
          ],
        },
      ]);
    });

    it("should take a symbol out of its group when dropped at the top level", () => {
      const { next } = drop(doc, { moving: ["c"], target: "b", zone: "after" });
      expect(next.nodes.find((n) => n.key === "c")?.parent).toBeUndefined();
      expect(treeOf(next)).toEqual([
        { key: "b" },
        { key: "c" },
        { key: "g", children: [{ key: "a" }] },
        { key: LINES, children: [{ key: "p" }] },
      ]);
    });

    it("should refit the group box to the members left", () => {
      const { next } = drop(doc, { moving: ["a"], target: "b", zone: "after" });
      expect(next.nodes.find((n) => n.key === "g")?.position).toEqual({
        x: 30,
        y: 0,
      });
    });

    it("should remove a group that the move leaves empty", () => {
      const { next } = drop(doc, { moving: ["a", "c"], target: "b", zone: "before" });
      expect(next.nodes.some((n) => n.key === "g")).toBe(false);
      expect(treeOf(next).map((b) => b.key)).toEqual(["c", "a", "b", LINES]);
    });

    it("should keep a container that the move leaves empty", () => {
      const withContainer = createDoc([
        createContainer("t"),
        createSymbol("a", { zIndex: 16, parent: "t" }),
        createSymbol("b", { zIndex: 32, x: 50 }),
      ]);
      const { actions, next } = drop(withContainer, {
        moving: ["a"],
        target: "b",
        zone: "before",
      });
      expect(actions.some((a) => a.type === "remove_node")).toBe(false);
      expect(next.nodes.some((n) => n.key === "t")).toBe(true);
      expect(next.nodes.find((n) => n.key === "a")?.parent).toBeUndefined();
    });

    it("should keep a group that holds only a container the move leaves empty", () => {
      const withContainer = createDoc([
        createGroup("g"),
        createContainer("t", "", "g"),
        createSymbol("a", { zIndex: 16, parent: "t" }),
        createSymbol("b", { zIndex: 32, x: 50 }),
      ]);
      const { actions, next } = drop(withContainer, {
        moving: ["a"],
        target: "b",
        zone: "before",
      });
      expect(actions.some((a) => a.type === "remove_node")).toBe(false);
      expect(next.nodes.find((n) => n.key === "t")?.parent).toBe("g");
    });

    it("should move a group with its members", () => {
      const { next } = drop(doc, { moving: ["g"], target: "b", zone: "after" });
      expect(treeOf(next).map((b) => b.key)).toEqual(["b", "g", LINES]);
      expect(next.nodes.find((n) => n.key === "a")?.parent).toBe("g");
    });

    it("should put a symbol under the lines", () => {
      const { next } = drop(doc, { moving: ["b"], target: LINES, zone: "after" });
      expect(next.nodes.find((n) => n.key === "b")?.zIndex).toBeLessThan(-1);
    });

    it("should write nothing for a drop that changes nothing", () => {
      const flat = createDoc([
        createSymbol("x", { zIndex: 16 }),
        createSymbol("y", { zIndex: 32 }),
      ]);
      expect(
        Layers.move({ nodes: flat.nodes, moving: ["x"], target: "y", zone: "after" }),
      ).toEqual([]);
    });

    it("should not put a group inside itself", () => {
      const nested = [
        ...doc.nodes,
        createGroup("h", "g"),
        createSymbol("d", { zIndex: 64, parent: "h" }),
      ];
      expect(
        Layers.move({ nodes: nested, moving: ["g"], target: "h", zone: "inside" }),
      ).toEqual([]);
    });

    it("should not drop inside an item that is not a group", () => {
      expect(
        Layers.move({ nodes: doc.nodes, moving: ["b"], target: "a", zone: "inside" }),
      ).toEqual([]);
    });

    describe("lock", () => {
      const lock = (nodes: schematic.Node[], key: string): schematic.Node[] =>
        nodes.map((n) => (n.key === key ? { ...n, locked: true } : n));

      it("should not move a locked symbol or a member of a locked group", () => {
        const lockedB = lock(doc.nodes, "b");
        expect(
          Layers.move({ nodes: lockedB, moving: ["b"], target: "g", zone: "after" }),
        ).toEqual([]);
        const lockedG = lock(doc.nodes, "g");
        expect(
          Layers.move({ nodes: lockedG, moving: ["a"], target: "b", zone: "after" }),
        ).toEqual([]);
      });

      it("should not drop into a locked group", () => {
        const nodes = lock(doc.nodes, "g");
        expect(
          Layers.move({ nodes, moving: ["b"], target: "g", zone: "inside" }),
        ).toEqual([]);
        expect(
          Layers.move({ nodes, moving: ["b"], target: "a", zone: "before" }),
        ).toEqual([]);
      });

      it("should keep a locked member of a moved group at its place in the order", () => {
        const { actions, next } = drop(createDoc(lock(doc.nodes, "a")), {
          moving: ["g"],
          target: "b",
          zone: "after",
        });
        expect(writtenZ(actions)).not.toContain("a");
        const z = (key: string) => next.nodes.find((n) => n.key === key)?.zIndex ?? 0;
        expect(z("a")).toBeLessThan(z("c"));
        expect(z("c")).toBeLessThan(z("b"));
      });
    });

    describe("group with nothing to stack", () => {
      it("should drop a symbol on an empty group at the bottom of the level", () => {
        const flat = createDoc([
          createSymbol("x", { zIndex: 16 }),
          createSymbol("y", { zIndex: 32 }),
          createGroup("e"),
        ]);
        expect(treeOf(flat).map((b) => b.key)).toEqual(["y", "x", LINES, "e"]);
        for (const zone of ["before", "after"] as const) {
          const { next } = drop(flat, { moving: ["x"], target: "e", zone });
          expect(treeOf(next).map((b) => b.key)).toEqual(["y", LINES, "x", "e"]);
        }
      });

      it("should drop a symbol on a group of junctions under the lowest member of its group", () => {
        const nested = createDoc(
          [
            ...doc.nodes,
            createGroup("h", "g"),
            createSymbol("j", { parent: "h", builtin: "cross_junction" }),
          ],
          [],
        );
        const { next } = drop(nested, { moving: ["b"], target: "h", zone: "before" });
        expect(treeOf(next)).toEqual([
          {
            key: "g",
            children: [
              { key: "c" },
              { key: "a" },
              { key: "b" },
              { key: "h", children: [] },
            ],
          },
        ]);
      });
    });
  });
});
