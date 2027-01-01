// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { schematic } from "@/schematic";

const nodeCfg = (raw: unknown): schematic.NodeConfig =>
  schematic.nodeConfigZ.parse(raw);

const edgeCfg = (raw: unknown): schematic.EdgeConfig =>
  schematic.edgeConfigZ.parse(raw);

const box = (): schematic.NodeConfig => nodeCfg({ variant: "box" });

const pipe = (): schematic.EdgeConfig => edgeCfg({ variant: "pipe" });

const node = (
  key: string,
  x: number,
  y: number,
  config: schematic.NodeConfig = box(),
): schematic.Node => ({
  key,
  position: { x, y },
  zIndex: 0,
  name: "",
  locked: false,
  config,
});

const edge = (
  key: string,
  srcNode: string,
  srcParam: string,
  tgtNode: string,
  tgtParam: string,
  config: schematic.EdgeConfig = pipe(),
): schematic.Edge => ({
  key,
  source: { node: srcNode, param: srcParam },
  target: { node: tgtNode, param: tgtParam },
  zIndex: 0,
  name: "",
  config,
});

const empty = (overrides: Partial<schematic.Schematic> = {}): schematic.Schematic =>
  schematic.schematicZ.parse({ name: "Test Schematic", ...overrides });

const group = (key: string): schematic.Node =>
  node(key, 0, 0, nodeCfg({ variant: "group_box" }));

const inGroup = (n: schematic.Node, parent: string): schematic.Node => ({
  ...n,
  parent,
});

const tank = (label: string, strokeHex?: string): schematic.NodeConfig =>
  nodeCfg({
    variant: "tank",
    label: { text: label },
    ...(strokeHex != null && { strokeColor: { type: "fixed", value: strokeHex } }),
  });

const apply = (
  state: schematic.Schematic,
  ...actions: schematic.Action[]
): schematic.Schematic => schematic.reduceAll(state, actions).next;

const set = (path: string[], value: unknown): schematic.Action =>
  schematic.set({ path, value });

const encoded = (state: schematic.Schematic, actions: schematic.Action[]) =>
  actions.map((a) => schematic.encode(state, a));

describe("schematic reducer", () => {
  describe("targets", () => {
    const state = empty({
      nodes: [
        group("g1"),
        inGroup(node("n1", 0, 0, tank("Pump")), "g1"),
        inGroup(node("n2", 1, 1), "g1"),
      ],
      edges: [edge("e1", "n1", "o", "n2", "i"), edge("e2", "n2", "o", "n1", "i")],
    });
    it.each([
      ["the name", set(["name"], "Other"), ["name"]],
      [
        "a node of a config edit",
        set(["nodes", "n1", "config", "label", "text"], "Tank"),
        ["n1"],
      ],
      [
        "an edge of a config edit",
        set(["edges", "e1", "config", "segments"], [{ direction: "x", length: 1 }]),
        ["e1"],
      ],
      [
        "a removed node and the edges that connect to it",
        schematic.removeNode({ key: "n1" }),
        ["n1", "e1", "e2"],
      ],
      [
        "a removed group box and the children that move out of it",
        schematic.removeNode({ key: "g1" }),
        ["g1", "n1", "n2"],
      ],
    ])("should name %s", (_, action, targets) => {
      expect(schematic.reduceAll(state, [action]).targets).toEqual(targets);
    });
  });

  describe("path actions", () => {
    it("should return a wire-form inverse that restores the config", () => {
      const state = empty({ nodes: [node("n1", 0, 0, tank("Pump"))] });
      const { next, inverse } = schematic.reduceAll(state, [
        set(["nodes", "n1", "config", "label", "max_inline_size"], 200),
      ]);
      expect(inverse).toEqual([
        set(["nodes", "n1", "config", "label", "max_inline_size"], 150),
      ]);
      expect(apply(next, ...inverse)).toEqual(state);
    });

    it("should keep the other configs by identity", () => {
      const state = empty({
        nodes: [node("n1", 0, 0, tank("Pump")), node("n2", 1, 1, tank("Valve"))],
      });
      const out = apply(state, set(["nodes", "n1", "config", "label", "text"], "Tank"));
      expect(mustAt(out.nodes, 1).config).toBe(mustAt(state.nodes, 1).config);
    });

    it("should keep the config of a node that moves by identity", () => {
      const state = empty({ nodes: [node("n1", 0, 0, tank("Pump"))] });
      const out = apply(
        state,
        schematic.setNodePosition({ key: "n1", position: { x: 9, y: 9 } }),
      );
      expect(mustAt(out.nodes, 0).config).toBe(mustAt(state.nodes, 0).config);
    });

    it.each([
      ["nodes", "position", "parent, locked, name, zIndex"],
      ["edges", "source", "name, zIndex"],
    ])("should name the fields of %s that a path may edit", (list, field, own) => {
      const state = empty({
        nodes: [node("a", 0, 0)],
        edges: [edge("a", "a", "o", "a", "i")],
      });
      expect(() => apply(state, set([list, "a", field], {}))).toThrow(
        `[Schematic] - a path into ${list} must go into the config of one entry or ` +
          `name one of ${own}`,
      );
    });

    it("should encode a field of a node and of an edge in its wire form", () => {
      const state = empty({
        nodes: [node("a", 0, 0)],
        edges: [edge("e1", "a", "o", "a", "i")],
      });
      expect(
        encoded(state, [
          set(["nodes", "a", "zIndex"], -2),
          set(["edges", "e1", "zIndex"], 3),
        ]),
      ).toEqual([
        set(["nodes", "a", "z_index"], -2),
        set(["edges", "e1", "z_index"], 3),
      ]);
    });

    it("should clear the parent of a node with a set of undefined", () => {
      const state = empty({ nodes: [group("g1"), inGroup(node("n1", 0, 0), "g1")] });
      const freed = apply(state, set(["nodes", "n1", "parent"], undefined));
      expect(freed.nodes[1]).toHaveProperty("parent", undefined);
    });

    it("should set the parent of a node inserted earlier in the batch", () => {
      const insert = schematic.setNode({ node: node("n1", 0, 0) });
      const batch = [insert, set(["nodes", "n1", "parent"], "g1")];
      // A dispatch applies the actions before the last one alone to encode the batch.
      apply(empty(), insert);
      expect(apply(empty(), ...batch).nodes).toEqual([inGroup(node("n1", 0, 0), "g1")]);
    });

    it("should edit the config of a node inserted earlier in the batch", () => {
      const insert = schematic.setNode({ node: node("n1", 0, 0, tank("Old")) });
      const before = structuredClone(insert);
      const out = apply(
        empty(),
        insert,
        set(["nodes", "n1", "config", "label", "text"], "New"),
      );
      expect(mustAt(out.nodes, 0).config).toEqual(tank("New"));
      expect(insert).toEqual(before);
    });

    it("should not classify a set of the name as a config edit", () => {
      expect(
        schematic.kindOf([
          set(["name"], "Other"),
          set(["nodes", "n1", "config", "label"], {}),
        ]),
      ).toEqual("transaction");
    });
  });

  describe("setChanged", () => {
    it("should keep an edit to another field that base does not hold", () => {
      const base = tank("Pump");
      const state = empty({ nodes: [node("n1", 0, 0, tank("Pump", "#ff0000"))] });
      const actions = schematic.setChanged({ key: "n1", base, next: tank("Valve") });
      const out = apply(state, ...encoded(state, actions));
      expect(mustAt(out.nodes, 0).config).toEqual(tank("Valve", "#ff0000"));
    });

    it("should name the node, its config, and its variant in each action", () => {
      const actions = schematic.setChanged({
        key: "n1",
        base: tank("Pump"),
        next: tank("Valve"),
      });
      expect(actions).toEqual([
        schematic.set({
          path: ["nodes", "n1", "config", "label", "text"],
          value: "Valve",
          guards: [{ path: ["nodes", "n1", "config", "variant"], value: "tank" }],
        }),
      ]);
    });

    it("should name the edge list for an edge config", () => {
      const segments = [{ direction: "x" as const, length: 5 }];
      const actions = schematic.setChanged({
        key: "e1",
        base: pipe(),
        next: edgeCfg({ variant: "pipe", segments }),
      });
      expect(actions).toEqual([
        schematic.set({
          path: ["edges", "e1", "config", "segments"],
          value: segments,
          guards: [{ path: ["edges", "e1", "config", "variant"], value: "pipe" }],
        }),
      ]);
    });

    it("should remove a field that next does not hold", () => {
      const base = tank("Pump", "#ff0000");
      const state = empty({ nodes: [node("n1", 0, 0, base)] });
      const actions = schematic.setChanged({ key: "n1", base, next: tank("Pump") });
      const out = apply(state, ...encoded(state, actions));
      expect(mustAt(out.nodes, 0).config).toEqual(tank("Pump"));
    });

    it("should replace the config when the symbol changes variant", () => {
      const base = tank("Pump");
      const next = nodeCfg({
        variant: "symbol",
        spec: { type: "builtin", name: "valve" },
      });
      const state = empty({ nodes: [node("n1", 0, 0, base)] });
      const actions = schematic.setChanged({ key: "n1", base, next });
      expect(mustAt(apply(state, ...encoded(state, actions)).nodes, 0).config).toEqual(
        next,
      );
    });

    it("should list no action when nothing differs", () => {
      const base = tank("Pump");
      expect(schematic.setChanged({ key: "n1", base, next: tank("Pump") })).toEqual([]);
    });
  });

  describe("kindOf", () => {
    const base = tank("Pump");
    const single = schematic.setChanged({ key: "n1", base, next: tank("Valve") });
    const both = schematic.setChanged({
      key: "n1",
      base,
      next: tank("Valve", "#ff0000"),
    });

    it("should classify config edits as one kind for any number of fields", () => {
      expect(schematic.kindOf(single)).toEqual("config");
      expect(schematic.kindOf(both)).toEqual("config");
      expect(schematic.kindOf([set(["nodes", "n1", "config"], base)])).toEqual(
        "config",
      );
    });

    it("should classify an edge config edit as a config edit", () => {
      expect(
        schematic.kindOf([set(["edges", "e1", "config", "segments"], [])]),
      ).toEqual("config");
    });

    it("should classify a config edit that rides on a move as a move", () => {
      const move = schematic.setNodePosition({ key: "n1", position: { x: 1, y: 1 } });
      expect(schematic.kindOf([move, ...single])).toEqual("move");
    });

    it("should classify a set of the name by its own type", () => {
      expect(schematic.kindOf([set(["name"], "New")])).toEqual("set");
    });

    it("should not classify a set of the name that rides on a move as a move", () => {
      const move = schematic.setNodePosition({ key: "n1", position: { x: 1, y: 1 } });
      expect(schematic.kindOf([move, set(["name"], "New")])).toEqual("transaction");
    });
  });

  describe("compact", () => {
    const moveTo = (key: string, x: number) =>
      schematic.setNodePosition({ key, position: { x, y: 0 } });
    const runs = (key: string, x: number) =>
      schematic.set({
        path: ["edges", key, "config", "segments"],
        value: [{ direction: "x", length: x }],
        guards: [{ path: ["edges", key, "config", "variant"], value: "pipe" }],
      });
    const start = empty({
      nodes: [node("a", 0, 0), node("b", 0, 0)],
      edges: [edge("ab", "a", "out", "b", "in"), edge("ba", "b", "out", "a", "in")],
    });
    const frames = [1, 2, 3].map((x) => [
      moveTo("a", x),
      moveTo("b", x),
      runs("ab", x),
      runs("ba", x),
    ]);

    it("should keep the last move of each node and the last path of each line", () => {
      const compacted = schematic.compact(frames.flat());
      expect(compacted).toEqual(frames[2]);
      expect(apply(start, ...compacted)).toEqual(apply(start, ...frames.flat()));
    });

    it("should undo a drag with one move of each node and one path of each line", () => {
      const { next, inverse } = schematic.reduceAll(start, frames.flat());
      const compacted = schematic.compact(inverse);
      expect(compacted).toHaveLength(4);
      expect(apply(next, ...compacted)).toEqual(start);
    });

    it("should keep a set when another edit of its line comes before the next one", () => {
      const list = [
        runs("ab", 1),
        set(["edges", "ab", "config", "variant"], "electric"),
        runs("ab", 2),
      ];
      expect(schematic.compact(list)).toEqual(list);
      expect(
        schematic.compact([runs("ab", 1), set(["name"], "New"), runs("ab", 2)]),
      ).toEqual([set(["name"], "New"), runs("ab", 2)]);
    });

    it("should keep each action that adds or removes", () => {
      const list = [
        moveTo("a", 1),
        schematic.removeNode({ key: "b" }),
        schematic.setNode({ node: node("b", 5, 5) }),
        moveTo("a", 2),
      ];
      expect(schematic.compact(list)).toEqual(list.slice(1));
    });
  });

  describe("immutability", () => {
    it("should leave the input state object unmodified", () => {
      const state = empty({ nodes: [node("n1", 0, 0)] });
      const before = structuredClone(state);
      schematic.reduceAll(state, [
        schematic.setNodePosition({ key: "n1", position: { x: 9, y: 9 } }),
      ]);
      expect(state).toEqual(before);
    });
    it("should return a new state object when any action mutates", () => {
      const state = empty({ nodes: [node("n1", 0, 0)] });
      const out = schematic.reduceAll(state, [
        schematic.setNodePosition({ key: "n1", position: { x: 9, y: 9 } }),
      ]);
      expect(out.next).not.toBe(state);
      expect(out.next.nodes).not.toBe(state.nodes);
    });
  });

  describe("zod parsing", () => {
    it("should reject an action with an unknown discriminator with a ZodError", () => {
      expect(() =>
        schematic.actionZ.parse({ type: "unknown", payload: { foo: 1 } }),
      ).toThrow(z.ZodError);
    });

    it("should reject a setNodePosition action missing required fields with a ZodError", () => {
      expect(() =>
        schematic.actionZ.parse({ type: "set_node_position", setNodePosition: {} }),
      ).toThrow(z.ZodError);
    });

    it("should reject a setNode action whose node holds no config", () => {
      expect(() =>
        schematic.actionZ.parse({
          type: "set_node",
          setNode: { node: { key: "n1", position: { x: 0, y: 0 } } },
        }),
      ).toThrow(z.ZodError);
    });

    it("should reject a setNode action whose config names no node variant", () => {
      expect(() =>
        schematic.actionZ.parse({
          type: "set_node",
          setNode: {
            node: { key: "n1", position: { x: 0, y: 0 }, config: { variant: "pipe" } },
          },
        }),
      ).toThrow(z.ZodError);
    });

    it("should accept a fully populated setNodePosition action", () => {
      const a = schematic.setNodePosition({ key: "n1", position: { x: 1, y: 2 } });
      expect(schematic.actionZ.parse(a)).toEqual(a);
    });
  });
});

describe("schematic reducer inverses", () => {
  it("should restore a replaced node at its place", () => {
    const state = empty({
      nodes: [node("n1", 1, 1, tank("Old", "#ff0000")), node("n2", 0, 0)],
    });
    const { next, inverse } = schematic.reduceAll(state, [
      schematic.setNode({ node: node("n1", 9, 9, tank("New")) }),
    ]);
    expect(inverse).toEqual([schematic.setNode({ node: mustAt(state.nodes, 0) })]);
    expect(apply(next, ...inverse)).toEqual(state);
  });

  describe("coalesced config edit undo (regression)", () => {
    it("should restore the original config after two rapid config edits", () => {
      const level = (l: string) =>
        nodeCfg({
          variant: "tank",
          label: { level: l },
          strokeColor: { type: "fixed", value: "#ff0000" },
        });
      const initial = empty({ nodes: [node("n1", 0, 0, level("p"))] });
      const edit = (state: schematic.Schematic, from: string, to: string) =>
        schematic.reduceAll(
          state,
          encoded(
            state,
            schematic.setChanged({ key: "n1", base: level(from), next: level(to) }),
          ),
        );
      const r1 = edit(initial, "p", "h2");
      const r2 = edit(r1.next, "h2", "h3");
      // Matches pushOnto's coalescing: inverse = [next.inverse, ...top.inverse]
      const mergedInverse = [...r2.inverse, ...r1.inverse];
      const restored = schematic.reduceAll(r2.next, mergedInverse).next;
      expect(mustAt(restored.nodes, 0).config).toEqual(mustAt(initial.nodes, 0).config);
    });
  });
});
