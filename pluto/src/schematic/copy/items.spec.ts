// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Copy } from "@/schematic/copy";

const node = (
  key: string,
  x: number,
  y: number,
  rest: Partial<schematic.Node> = {},
): schematic.Node => ({
  key,
  name: key.toUpperCase(),
  position: { x, y },
  zIndex: 0,
  locked: false,
  config: schematic.nodeConfigZ.parse({ variant: "tank" }),
  ...rest,
});

const pipe = (
  key: string,
  source: string,
  target: string,
  bends: schematic.Edge["config"]["bends"] = [],
): schematic.Edge =>
  schematic.edgeZ.parse({
    key,
    source: { node: source, param: "out" },
    target: { node: target, param: "in" },
    config: { variant: "pipe", bends },
  });

const group = schematic.nodeConfigZ.parse({ variant: "group_box" });

const container = (key: string, width: number, height: number): schematic.Node =>
  node(key, 0, 0, {
    zIndex: -1,
    config: schematic.nodeConfigZ.parse({
      variant: "group_box",
      wall: {
        kind: "sealed",
        outline: { type: "builtin", name: "outline_can" },
        dimensions: { width, height },
      },
    }),
  });

const NONE: Copy.ParentOf = () => undefined;

// Returns the copies by the key of their original, and the copied lines.
const placed = (params: Copy.PlaceParams) => {
  const { actions, remap, keys } = Copy.place(params);
  const { next } = schematic.reduceAll(
    schematic.schematicZ.parse({ name: "doc", nodes: [], edges: [] }),
    actions,
  );
  const copies = new Map(next.nodes.map((n) => [n.key, n]));
  return {
    keys,
    remap,
    edges: next.edges,
    copyOf: (key: string) => copies.get(remap.get(key) ?? ""),
  };
};

describe("copy", () => {
  describe("take", () => {
    const DOC: Copy.Items = {
      nodes: [node("a", 0, 0), node("b", 10, 20), node("c", 50, 50)],
      edges: [pipe("e1", "a", "b"), pipe("e2", "b", "c")],
    };

    it.each([
      { keys: ["a", "b", "e1"], lines: "selected", taken: ["a", "b", "e1"] },
      { keys: ["a", "b"], lines: "selected", taken: ["a", "b"] },
      { keys: ["a", "e2"], lines: "selected", taken: ["a", "e2"] },
      { keys: ["a", "b"], lines: "between", taken: ["a", "b", "e1"] },
      { keys: ["a", "e2"], lines: "between", taken: ["a"] },
      { keys: ["gone"], lines: "selected", taken: [] },
    ] as const)("should take $taken for $keys and the lines $lines", (params) => {
      const { nodes, edges } = Copy.take(DOC, params.keys, params.lines);
      expect([...nodes, ...edges].map(({ key }) => key)).toEqual(params.taken);
    });
  });

  describe("place", () => {
    it("should copy the nodes and the lines between them under new keys", () => {
      const items = {
        nodes: [node("a", 0, 0), node("b", 10, 20)],
        edges: [pipe("e1", "a", "b", [{ x: 5, y: 7 }])],
      };
      const { copyOf, edges, keys, remap } = placed({
        items,
        offset: { x: 30, y: 1 },
        parentOf: NONE,
      });
      const [a, b] = [copyOf("a"), copyOf("b")];
      expect(a).toEqual({ ...items.nodes[0], key: a?.key, position: { x: 30, y: 1 } });
      expect(b).toEqual({ ...items.nodes[1], key: b?.key, position: { x: 40, y: 21 } });
      expect(edges).toEqual([
        {
          ...items.edges[0],
          key: edges[0].key,
          source: { node: a?.key, param: "out" },
          target: { node: b?.key, param: "in" },
          config: { ...items.edges[0].config, bends: [{ x: 35, y: 8 }] },
        },
      ]);
      expect([...remap.keys()]).toEqual(["a", "b"]);
      expect(keys).toEqual([a?.key, b?.key, edges[0].key]);
      expect(new Set(["a", "b", "e1", ...keys]).size).toBe(6);
    });

    it("should leave out a line with an end that is not copied", () => {
      const items = { nodes: [node("a", 0, 0)], edges: [pipe("e1", "a", "gone")] };
      const { keys, remap } = placed({
        items,
        offset: { x: 1, y: 1 },
        parentOf: NONE,
      });
      expect(keys).toEqual([remap.get("a")]);
    });

    it("should unlock the copy of a locked node", () => {
      const items = { nodes: [node("a", 0, 0, { locked: true })], edges: [] };
      const { copyOf } = placed({ items, offset: { x: 1, y: 1 }, parentOf: NONE });
      expect(copyOf("a")?.locked).toBe(false);
    });

    it("should put a copy in the copy of its group, else where parentOf says", () => {
      const items = {
        nodes: [
          node("g", 0, 0, { config: group }),
          node("a", 1, 1, { parent: "g" }),
          node("b", 2, 2, { parent: "elsewhere" }),
          node("c", 3, 3),
          node("d", 4, 4, { parent: "elsewhere" }),
        ],
        edges: [],
      };
      const { copyOf } = placed({
        items,
        offset: { x: 0, y: 0 },
        parentOf: (_, original) => (original.key === "b" ? "other" : undefined),
      });
      expect(copyOf("a")?.parent).toBe(copyOf("g")?.key);
      expect(copyOf("b")?.parent).toBe("other");
      expect(copyOf("g")).not.toHaveProperty("parent");
      expect(copyOf("c")).not.toHaveProperty("parent");
      expect(copyOf("d")).not.toHaveProperty("parent");
    });
  });

  describe("containerOf", () => {
    const SIZE = { width: 20, height: 20 };

    it.each([
      {
        name: "the container that holds its center",
        at: { x: 285, y: 70 },
        size: SIZE,
      },
      { name: "no container outside each wall", at: { x: 440, y: 40 }, size: SIZE },
      { name: "no container at its center", at: { x: 295, y: 70 }, size: SIZE },
      { name: "the container at its top left", at: { x: 295, y: 70 }, size: null },
    ])("should give $name", ({ name, at, size }) => {
      const original = node("a", 40, 40);
      const parentOf = Copy.containerOf([container("c", 300, 200), original], {
        sizeOf: () => size,
        boxOf: () => null,
      });
      expect(parentOf({ ...original, position: at }, original)).toBe(
        name.startsWith("no") ? undefined : "c",
      );
    });
  });
});
