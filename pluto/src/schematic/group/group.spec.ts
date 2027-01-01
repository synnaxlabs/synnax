// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box as spatial, color, xy } from "@synnaxlabs/x";
import { assert, describe, expect, it } from "vitest";

import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";
import type { Diagram } from "@/vis/diagram";

const box = schematic.nodeConfigZ.parse({ variant: "box" });

// The config that the upgrade gives a group of 0.62.
const groupConfig = (): Node.GroupBox.Config =>
  Node.GroupBox.createConfig({
    label: schematic.labelConfigZ.parse({ hidden: true }),
    padding: { top: 40, right: 20, bottom: 20, left: 20 },
  });

const node = (
  key: string,
  x = 0,
  y = 0,
  parent?: string,
  config: schematic.NodeConfig = box,
): schematic.Node => ({
  key,
  name: "",
  position: { x, y },
  zIndex: 0,
  locked: false,
  config,
  ...(parent != null && { parent }),
});

const group = (key: string, x = 0, y = 0, parent?: string): schematic.Node =>
  node(key, x, y, parent, groupConfig());

const doc = (nodes: schematic.Node[]): schematic.Schematic =>
  schematic.schematicZ.parse({ name: "doc", nodes });

const configsByKey = (
  nodes: readonly schematic.Node[],
): Record<string, schematic.ElementConfig> =>
  Object.fromEntries(nodes.map((n) => [n.key, n.config]));

// outer holds mid1 (which holds inner1) and mid2, side stands alone, and l1, l2,
// and l3 are loose symbols.
const forestNodes = [
  group("outer"),
  group("mid1", 10, 10, "outer"),
  group("inner1", 20, 20, "mid1"),
  group("mid2", 30, 30, "outer"),
  group("side", 40, 40),
  node("s1", 1, 1, "outer"),
  node("s2", 2, 2, "mid1"),
  node("s3", 3, 3, "mid1"),
  node("s4", 4, 4, "mid2"),
  node("s5", 5, 5, "mid2"),
  node("s6", 6, 6, "inner1"),
  node("s7", 7, 7, "inner1"),
  node("s8", 8, 8, "side"),
  node("s9", 9, 9, "side"),
  node("l1", 50, 50),
  node("l2", 60, 60),
  node("l3", 70, 70),
];
const forest = configsByKey(forestNodes);
const forestParentOf = Group.buildParentOf(forestNodes);
const unlocked: ReadonlySet<string> = new Set();

const pipe = (key: string, from: string, to: string): schematic.Edge =>
  schematic.edgeZ.parse({
    key,
    source: { node: from, param: "1" },
    target: { node: to, param: "2" },
    config: { variant: "pipe" },
  });

// e1 joins two members of inner1, e2 joins inner1 to mid1, e3 joins mid1 to mid2, e4
// leaves outer for side, e5 joins two members of side, and e6 joins two loose symbols.
const forestLines = [
  pipe("e1", "s6", "s7"),
  pipe("e2", "s6", "s2"),
  pipe("e3", "s2", "s4"),
  pipe("e4", "s1", "s8"),
  pipe("e5", "s8", "s9"),
  pipe("e6", "l1", "l2"),
];

const lock = (nodes: schematic.Node[], ...keys: string[]): schematic.Node[] =>
  nodes.map((n) => (keys.includes(n.key) ? { ...n, locked: true } : n));

const move = (key: string, x: number, y: number): Diagram.Move => ({
  key,
  position: { x, y },
});

// Applies the actions with the client reducer, as a dispatch does.
const reduce = (
  nodes: schematic.Node[],
  actions: schematic.Action[],
): schematic.Node[] => schematic.reduceAll(doc(nodes), actions).next.nodes;

describe("group", () => {
  describe("buildParentOf", () => {
    it("should map each grouped node to its group across the forest", () => {
      const parentOf = Group.buildParentOf(forestNodes);
      expect(parentOf.size).toEqual(12);
      expect(parentOf.get("mid1")).toEqual("outer");
      expect(parentOf.get("mid2")).toEqual("outer");
      expect(parentOf.get("inner1")).toEqual("mid1");
      expect(parentOf.get("s6")).toEqual("inner1");
      expect(parentOf.get("s4")).toEqual("mid2");
      expect(parentOf.get("s8")).toEqual("side");
      expect(parentOf.has("outer")).toEqual(false);
      expect(parentOf.has("l1")).toEqual(false);
    });
  });

  describe("childrenOf", () => {
    it("should list the children of each group in node order", () => {
      const children = Group.childrenOf(forestParentOf);
      expect(children.get("outer")).toEqual(["mid1", "mid2", "s1"]);
      expect(children.get("mid1")).toEqual(["inner1", "s2", "s3"]);
      expect(children.get("side")).toEqual(["s8", "s9"]);
      expect(children.has("l1")).toEqual(false);
    });
  });

  describe("canGroup", () => {
    it("should allow three loose symbols", () => {
      expect(Group.canGroup(["l1", "l2", "l3"], forestNodes, forestParentOf)).toEqual(
        true,
      );
    });

    it("should reject a single symbol", () => {
      expect(Group.canGroup(["s6"], forestNodes, forestParentOf)).toEqual(false);
    });

    it("should reject a group selected with its members", () => {
      const selected = Group.withMembers(["outer"], forestParentOf);
      expect(Group.canGroup(selected, forestNodes, forestParentOf)).toEqual(false);
    });

    it("should reject members that resolve to the same outermost group", () => {
      expect(
        Group.canGroup(["s6", "s4", "s2", "s1"], forestNodes, forestParentOf),
      ).toEqual(false);
    });

    it("should allow deep members of different groups", () => {
      expect(Group.canGroup(["s6", "s8"], forestNodes, forestParentOf)).toEqual(true);
    });

    it("should allow a whole group plus a loose symbol", () => {
      const selected = [...Group.withMembers(["side"], forestParentOf), "l1"];
      expect(Group.canGroup(selected, forestNodes, forestParentOf)).toEqual(true);
    });

    it("should ignore keys without nodes", () => {
      expect(Group.canGroup(["s6", "edge1"], forestNodes, forestParentOf)).toEqual(
        false,
      );
    });
  });

  describe("createActions", () => {
    const flatNodes = [
      node("a"),
      node("b", 100, 20),
      node("c", -40, 60),
      node("d", 15, -25),
      node("e", 70, 80),
    ];

    it("should insert a group anchored at the members' min corner", () => {
      const result = Group.createActions({
        selected: ["c", "a", "e", "b", "d"],
        nodes: flatNodes,
      });
      const inserted = result?.actions[0];
      expect(inserted).toMatchObject({
        type: "set_node",
        setNode: {
          node: {
            position: { x: -40, y: -25 },
            zIndex: -1,
            config: { variant: "group_box" },
          },
        },
      });
      assert(inserted?.type === "set_node");
      const { key } = inserted.setNode.node;
      expect(result?.actions.slice(1)).toEqual(
        ["c", "a", "e", "b", "d"].map((m) =>
          schematic.set({ path: ["nodes", m, "parent"], value: key }),
        ),
      );
      expect(result?.selection).toEqual([key, "c", "a", "e", "b", "d"]);
    });

    it("should group a member's outermost group, not the member", () => {
      const result = Group.createActions({
        selected: ["s6", "l1", "s8"],
        nodes: forestNodes,
      });
      expect(result?.actions[0]).toMatchObject({
        setNode: { node: { position: xy.ZERO } },
      });
      expect(
        result?.actions.slice(1).map((a) => (a.type === "set" ? a.set.path[1] : null)),
      ).toEqual(["outer", "l1", "side"]);
      expect(result?.selection.slice(1)).toEqual([
        "outer",
        "l1",
        "side",
        "mid1",
        "inner1",
        "s6",
        "s7",
        "s2",
        "s3",
        "mid2",
        "s4",
        "s5",
        "s1",
        "s8",
        "s9",
      ]);
    });

    it("should return null when the selection resolves to one symbol", () => {
      const result = Group.createActions({ selected: ["l1"], nodes: forestNodes });
      expect(result).toBeNull();
    });

    it("should return null when the selection holds one group and its members", () => {
      const result = Group.createActions({
        selected: Group.withMembers(["side"], forestParentOf),
        nodes: forestNodes,
      });
      expect(result).toBeNull();
    });
  });

  describe("withMembers", () => {
    it("should add a selected group's members recursively", () => {
      expect(Group.withMembers(["outer"], forestParentOf)).toEqual([
        "outer",
        "mid1",
        "inner1",
        "s6",
        "s7",
        "s2",
        "s3",
        "mid2",
        "s4",
        "s5",
        "s1",
      ]);
    });

    it("should close over each selected key", () => {
      expect(Group.withMembers(["inner1", "l1", "side"], forestParentOf)).toEqual([
        "inner1",
        "l1",
        "side",
        "s6",
        "s7",
        "s8",
        "s9",
      ]);
    });

    it("should not duplicate a member already selected", () => {
      expect(Group.withMembers(["s6", "inner1"], forestParentOf)).toEqual([
        "s6",
        "inner1",
        "s7",
      ]);
    });
  });

  describe("fanOutMoves", () => {
    it("should apply a moved group's delta to every symbol inside it", () => {
      const actions = Group.fanOutMoves(doc(forestNodes), [
        schematic.setNodePosition({ key: "outer", position: { x: 5, y: -5 } }),
      ]);
      expect(actions.slice(1)).toEqual([
        schematic.setNodePosition({ key: "mid1", position: { x: 15, y: 5 } }),
        schematic.setNodePosition({ key: "inner1", position: { x: 25, y: 15 } }),
        schematic.setNodePosition({ key: "s6", position: { x: 11, y: 1 } }),
        schematic.setNodePosition({ key: "s7", position: { x: 12, y: 2 } }),
        schematic.setNodePosition({ key: "s2", position: { x: 7, y: -3 } }),
        schematic.setNodePosition({ key: "s3", position: { x: 8, y: -2 } }),
        schematic.setNodePosition({ key: "mid2", position: { x: 35, y: 25 } }),
        schematic.setNodePosition({ key: "s4", position: { x: 9, y: -1 } }),
        schematic.setNodePosition({ key: "s5", position: { x: 10, y: 0 } }),
        schematic.setNodePosition({ key: "s1", position: { x: 6, y: -4 } }),
      ]);
    });

    it("should fan out each moved group in a batch", () => {
      const actions = Group.fanOutMoves(doc(forestNodes), [
        schematic.setNodePosition({ key: "mid2", position: { x: 31, y: 31 } }),
        schematic.setNodePosition({ key: "side", position: { x: 42, y: 38 } }),
      ]);
      expect(actions.slice(2)).toEqual([
        schematic.setNodePosition({ key: "s4", position: { x: 5, y: 5 } }),
        schematic.setNodePosition({ key: "s5", position: { x: 6, y: 6 } }),
        schematic.setNodePosition({ key: "s8", position: { x: 10, y: 6 } }),
        schematic.setNodePosition({ key: "s9", position: { x: 11, y: 7 } }),
      ]);
    });

    it("should skip keys already moved in the batch", () => {
      const actions = Group.fanOutMoves(doc(forestNodes), [
        schematic.setNodePosition({ key: "mid1", position: { x: 20, y: 10 } }),
        schematic.setNodePosition({ key: "s2", position: { x: 0, y: 0 } }),
      ]);
      expect(actions).toHaveLength(6);
      expect(actions).not.toContainEqual(
        schematic.setNodePosition({ key: "s2", position: { x: 12, y: 2 } }),
      );
    });

    it("should fan out even when the delta is zero", () => {
      const actions = Group.fanOutMoves(doc(forestNodes), [
        schematic.setNodePosition({ key: "inner1", position: { x: 20, y: 20 } }),
      ]);
      expect(actions.slice(1)).toEqual([
        schematic.setNodePosition({ key: "s6", position: { x: 6, y: 6 } }),
        schematic.setNodePosition({ key: "s7", position: { x: 7, y: 7 } }),
      ]);
    });

    it("should leave moves of non-group symbols untouched", () => {
      const input = [
        schematic.setNodePosition({ key: "l1", position: { x: 1, y: 1 } }),
        schematic.setNodePosition({ key: "s2", position: { x: 2, y: 3 } }),
      ];
      expect(Group.fanOutMoves(doc(forestNodes), input)).toEqual(input);
    });

    it("should return batches without position changes unchanged", () => {
      const input = [schematic.removeNode({ key: "s2" })];
      expect(Group.fanOutMoves(doc(forestNodes), input)).toBe(input);
    });
  });

  describe("pinnedOf", () => {
    it("should pin a locked group, everything inside it, and the lines it holds", () => {
      const pinned = Group.pinnedOf(lock(forestNodes, "mid1"), forestLines);
      expect(pinned).toEqual(
        new Set(["mid1", "inner1", "s6", "s7", "s2", "s3", "e1", "e2"]),
      );
    });

    it("should pin a locked symbol but no line that touches it", () => {
      expect(Group.pinnedOf(lock(forestNodes, "l1"), forestLines)).toEqual(
        new Set(["l1"]),
      );
    });

    it("should pin nothing when nothing is locked", () => {
      expect(Group.pinnedOf(forestNodes, forestLines).size).toBe(0);
    });
  });

  describe("pinNodes", () => {
    it("should make each pinned node neither draggable nor selectable", () => {
      const pinned = Group.pinNodes(forestNodes, new Set(["l1", "side"]));
      for (const [i, n] of pinned.entries())
        if (n.key === "l1" || n.key === "side")
          expect(n).toEqual({ ...forestNodes[i], draggable: false, selectable: false });
        else expect(n).toBe(forestNodes[i]);
    });

    it("should return the input when nothing is pinned", () => {
      expect(Group.pinNodes(forestNodes, unlocked)).toBe(forestNodes);
    });
  });

  describe("pinLines", () => {
    it("should make each pinned line not selectable", () => {
      const pinned = Group.pinLines(forestLines, new Set(["e5"]));
      expect(pinned.filter((e) => e.selectable === false).map((e) => e.key)).toEqual([
        "e5",
      ]);
    });

    it("should return the input when nothing is pinned", () => {
      expect(Group.pinLines(forestLines, unlocked)).toBe(forestLines);
    });
  });

  describe("lockedOf", () => {
    it("should return the keys of the locked nodes", () => {
      const nodes = [{ ...group("g1"), locked: true }, group("g2"), node("s1")];
      expect(Group.lockedOf(nodes)).toEqual(new Set(["g1"]));
    });
  });

  describe("seenOf", () => {
    it("should tell which groups draw something of their own, without containers", () => {
      const { createConfig } = Node.GroupBox;
      const wall = schematic.wallZ.parse({
        kind: "sealed",
        outline: { type: "builtin", name: "outline_can" },
        dimensions: { width: 200, height: 100 },
      });
      const nodes = [
        group("old"),
        node("tank", 0, 0, undefined, createConfig({ assembly: true })),
        node("vessel", 0, 0, undefined, createConfig({ wall })),
        { ...node("named", 0, 0, undefined, createConfig()), name: "Pumps" },
        node("s1"),
      ];
      expect(Group.seenOf(nodes)).toEqual(
        new Map([
          ["old", false],
          ["tank", false],
          ["named", true],
        ]),
      );
    });
  });

  describe("isLocked", () => {
    const params = (keys: string[], nodes: schematic.Node[]) => ({
      keys,
      parentOf: forestParentOf,
      lines: forestLines,
      pinned: Group.pinnedOf(nodes, forestLines),
    });

    it("should be true when each symbol and group that acts alone is pinned", () => {
      const nodes = lock(forestNodes, "mid1", "l1");
      expect(Group.isLocked(params(["mid1", "s2", "e1", "l1"], nodes))).toBe(true);
    });

    it("should be false when one of them is not pinned", () => {
      expect(Group.isLocked(params(["l1", "l2"], lock(forestNodes, "l1")))).toBe(false);
    });

    it("should be false for lines alone", () => {
      expect(Group.isLocked(params(["e6"], lock(forestNodes, "l1")))).toBe(false);
    });
  });

  describe("lockActions", () => {
    it("should lock each symbol and group that acts alone, and no line", () => {
      const keys = ["mid1", "s2", "l1", "e6"];
      const actions = Group.lockActions({
        nodes: forestNodes,
        lines: forestLines,
        keys,
      });
      expect(Group.lockedOf(reduce(forestNodes, actions))).toEqual(
        new Set(["mid1", "l1"]),
      );
    });

    it("should unlock the keys when each of them is locked", () => {
      const nodes = lock(forestNodes, "l1", "l2");
      const keys = ["l1", "l2"];
      const actions = Group.lockActions({ nodes, lines: forestLines, keys });
      expect(Group.lockedOf(reduce(nodes, actions)).size).toBe(0);
    });

    it("should lock all of the keys when only some of them are locked", () => {
      const nodes = lock(forestNodes, "l1");
      const keys = ["l1", "l2"];
      const actions = Group.lockActions({ nodes, lines: forestLines, keys });
      expect(actions).toHaveLength(1);
      expect(Group.lockedOf(reduce(nodes, actions))).toEqual(new Set(["l1", "l2"]));
    });

    it("should set the lock it is given, with no action for a node that has it", () => {
      const nodes = lock(forestNodes, "l1");
      const params = { nodes, lines: forestLines, keys: ["l1"] };
      expect(Group.lockActions({ ...params, locked: true })).toEqual([]);
      const actions = Group.lockActions({ ...params, locked: false });
      expect(Group.lockedOf(reduce(nodes, actions)).size).toBe(0);
    });
  });

  describe("unlockActions", () => {
    it("should unlock every locked node", () => {
      const nodes = lock(forestNodes, "mid1", "l1");
      expect(Group.lockedOf(reduce(nodes, Group.unlockActions(nodes))).size).toBe(0);
    });

    it("should return no action when nothing is locked", () => {
      expect(Group.unlockActions(forestNodes)).toEqual([]);
    });
  });

  describe("lockHolderOf", () => {
    it("should return a locked member of a group that is not locked", () => {
      expect(Group.lockHolderOf("s6", forestParentOf, new Set(["s6"]))).toBe("s6");
    });

    it("should return the outermost locked group around the key", () => {
      const locked = new Set(["inner1", "mid1", "s6"]);
      expect(Group.lockHolderOf("s6", forestParentOf, locked)).toBe("mid1");
    });
  });

  describe("closure", () => {
    it("should expand a deep member to its outermost group and its contents", () => {
      expect(Group.closure(["s6"], forestParentOf)).toEqual([
        "outer",
        "mid1",
        "inner1",
        "s6",
        "s7",
        "s2",
        "s3",
        "mid2",
        "s4",
        "s5",
        "s1",
      ]);
    });

    it("should pass loose symbols through", () => {
      expect(Group.closure(["l1", "l2"], forestParentOf)).toEqual(["l1", "l2"]);
    });

    it("should not duplicate a group clicked alongside its member", () => {
      expect(Group.closure(["s8", "side"], forestParentOf)).toEqual([
        "side",
        "s8",
        "s9",
      ]);
    });

    it("should expand each root of a multi-group selection", () => {
      expect(Group.closure(["s6", "l1", "s8"], forestParentOf)).toEqual([
        "outer",
        "l1",
        "side",
        "mid1",
        "inner1",
        "s6",
        "s7",
        "s2",
        "s3",
        "mid2",
        "s4",
        "s5",
        "s1",
        "s8",
        "s9",
      ]);
    });
  });

  describe("closure in a focus", () => {
    it("should resolve a key to the item of the focus that holds it", () => {
      expect(Group.closure(["s6"], forestParentOf, "mid1")).toEqual([
        "inner1",
        "s6",
        "s7",
      ]);
    });

    it("should keep a direct member of the focus alone", () => {
      expect(Group.closure(["s2"], forestParentOf, "mid1")).toEqual(["s2"]);
    });

    it("should resolve a key outside the focus to its outermost group", () => {
      expect(Group.closure(["s8"], forestParentOf, "mid1")).toEqual([
        "side",
        "s8",
        "s9",
      ]);
    });
  });

  describe("drillIn", () => {
    it("should select a grouped member alone", () => {
      expect(Group.drillIn("s6", forestParentOf, unlocked)).toEqual(["s6"]);
    });

    it("should select a nested group with its members", () => {
      expect(Group.drillIn("mid1", forestParentOf, unlocked)).toEqual([
        "mid1",
        "inner1",
        "s6",
        "s7",
        "s2",
        "s3",
      ]);
    });

    it("should not drill into an outermost group", () => {
      expect(Group.drillIn("outer", forestParentOf, unlocked)).toBeNull();
    });

    it("should not drill into a loose symbol", () => {
      expect(Group.drillIn("l1", forestParentOf, unlocked)).toBeNull();
    });

    it("should not drill into an unknown key", () => {
      expect(Group.drillIn("nope", forestParentOf, unlocked)).toBeNull();
    });

    it("should not drill under a locked root group", () => {
      const locked = new Set(["outer"]);
      expect(Group.drillIn("s6", forestParentOf, locked)).toBeNull();
      expect(Group.drillIn("mid1", forestParentOf, locked)).toBeNull();
    });

    it("should not drill under a locked inner group", () => {
      const locked = new Set(["mid1"]);
      expect(Group.drillIn("s2", forestParentOf, locked)).toBeNull();
      expect(Group.drillIn("s6", forestParentOf, locked)).toBeNull();
      expect(Group.drillIn("s4", forestParentOf, locked)).toEqual(["s4"]);
    });

    it("should still drill in a sibling unlocked group", () => {
      expect(Group.drillIn("s8", forestParentOf, new Set(["outer"]))).toEqual(["s8"]);
    });
  });

  describe("ownerOf", () => {
    it("should return the innermost group that holds both ends", () => {
      const [e1, e2, e3, e4, e5, e6] = forestLines;
      expect(Group.ownerOf(e1, forestParentOf)).toBe("inner1");
      expect(Group.ownerOf(e2, forestParentOf)).toBe("mid1");
      expect(Group.ownerOf(e3, forestParentOf)).toBe("outer");
      expect(Group.ownerOf(e5, forestParentOf)).toBe("side");
      expect(Group.ownerOf(e4, forestParentOf)).toBeNull();
      expect(Group.ownerOf(e6, forestParentOf)).toBeNull();
    });
  });

  describe("holdersOf", () => {
    it("should return the owner and each group above it", () => {
      expect(Group.holdersOf(forestLines[0], forestParentOf)).toEqual([
        "inner1",
        "mid1",
        "outer",
      ]);
      expect(Group.holdersOf(forestLines[3], forestParentOf)).toEqual([]);
    });
  });

  describe("withLines", () => {
    it("should add the lines that a selected group holds", () => {
      expect(
        Group.withLines(["side", "s8", "s9"], forestParentOf, forestLines),
      ).toEqual(["side", "s8", "s9", "e5"]);
    });

    it("should not add a line between loose symbols", () => {
      expect(Group.withLines(["l1", "l2"], forestParentOf, forestLines)).toEqual([
        "l1",
        "l2",
      ]);
    });
  });

  describe("rootOf", () => {
    it("should return the outermost group that holds the key", () => {
      expect(Group.rootOf(forestParentOf, "s6")).toBe("outer");
      expect(Group.rootOf(forestParentOf, "s8")).toBe("side");
    });

    it("should return a key that no group holds", () => {
      expect(Group.rootOf(forestParentOf, "l1")).toBe("l1");
      expect(Group.rootOf(forestParentOf, "outer")).toBe("outer");
    });
  });

  describe("straightenableOf", () => {
    const keysOf = (lines: schematic.Edge[]): string[] => lines.map((l) => l.key);

    it("should return the lines with one end in the selection", () => {
      expect(
        keysOf(Group.straightenableOf(["l1"], forestLines, forestParentOf, unlocked)),
      ).toEqual(["e6"]);
    });

    it("should count a member of a selected group as in the selection", () => {
      expect(
        keysOf(Group.straightenableOf(["side"], forestLines, forestParentOf, unlocked)),
      ).toEqual(["e4"]);
    });

    it("should return a line with both ends in the selection", () => {
      expect(
        keysOf(
          Group.straightenableOf(["l1", "l2"], forestLines, forestParentOf, unlocked),
        ),
      ).toEqual(["e6"]);
    });

    it("should count a pinned key as outside the selection", () => {
      expect(
        keysOf(
          Group.straightenableOf(
            ["l1", "l2"],
            forestLines,
            forestParentOf,
            new Set(["l2"]),
          ),
        ),
      ).toEqual(["e6"]);
      expect(
        keysOf(
          Group.straightenableOf(["e6"], forestLines, forestParentOf, new Set(["e6"])),
        ),
      ).toEqual([]);
    });
  });

  describe("unitsOf", () => {
    it("should drop the members and lines that a selected group holds", () => {
      const selected = [
        ...Group.withLines(
          Group.withMembers(["mid1"], forestParentOf),
          forestParentOf,
          forestLines,
        ),
        "l1",
        "e6",
      ];
      expect(Group.unitsOf(selected, forestParentOf, forestLines)).toEqual([
        "mid1",
        "l1",
        "e6",
      ]);
    });

    it("should keep a member selected without its group", () => {
      expect(Group.unitsOf(["s6", "e1"], forestParentOf, forestLines)).toEqual([
        "s6",
        "e1",
      ]);
    });
  });

  describe("wholeOf", () => {
    const s = { nodes: forestNodes, edges: [] };

    it("should return the group that the keys select as a whole", () => {
      const keys = Group.withMembers(["outer"], forestParentOf);
      expect(Group.wholeOf(keys, s)).toBe("outer");
      expect(Group.wholeOf(["inner1", "s6", "s7"], s)).toBe("inner1");
    });

    it.each([
      ["nothing", []],
      ["a symbol", ["l1"]],
      ["a member with no group", ["s1"]],
      ["a group and a loose symbol", ["side", "s8", "s9", "l1"]],
      ["two groups", ["mid2", "side"]],
    ])("should return null for %s", (_, keys) => {
      expect(Group.wholeOf(keys, s)).toBeNull();
    });

    it("should return null for an assembly", () => {
      const assembly = {
        ...group("g"),
        config: Node.GroupBox.createConfig({ assembly: true }),
      };
      expect(
        Group.wholeOf(["g", "a"], {
          nodes: [assembly, node("a", 0, 0, "g")],
          edges: [],
        }),
      ).toBeNull();
    });
  });

  describe("itemOf", () => {
    it.each<[string, string | null, string]>([
      ["s6", "outer", "mid1"],
      ["s6", "mid1", "inner1"],
      ["s6", "inner1", "s6"],
      ["s6", null, "outer"],
      ["s6", "side", "outer"],
      ["outer", "outer", "outer"],
      ["l1", "outer", "l1"],
    ])("should give the item that holds %s, inside %s, as %s", (key, group, item) => {
      expect(Group.itemOf(key, group, forestParentOf)).toBe(item);
    });
  });

  describe("removeActions", () => {
    it("should remove the keys but for what a lock holds", () => {
      const nodes = [
        { ...group("g"), locked: true },
        node("a", 0, 0, "g"),
        node("b", 0, 0, "g"),
        node("c"),
        node("d"),
      ];
      const edges = [pipe("held", "a", "b"), pipe("free", "c", "d")];
      expect(
        Group.removeActions({ nodes, edges }, ["g", "a", "held", "c", "free", "gone"]),
      ).toEqual([
        schematic.removeNode({ key: "c" }),
        schematic.removeEdge({ key: "free" }),
      ]);
    });
  });

  describe("isInsideAny", () => {
    it("should hold for a key that one of the groups holds at any depth", () => {
      expect(Group.isInsideAny("s6", new Set(["side", "outer"]), forestParentOf)).toBe(
        true,
      );
      expect(Group.isInsideAny("s6", new Set(["side"]), forestParentOf)).toBe(false);
      expect(Group.isInsideAny("outer", new Set(["outer"]), forestParentOf)).toBe(
        false,
      );
    });
  });

  describe("isInside", () => {
    it("should find a key at any depth of a group", () => {
      expect(Group.isInside("s6", "outer", forestParentOf)).toBe(true);
      expect(Group.isInside("s6", "mid2", forestParentOf)).toBe(false);
      expect(Group.isInside("outer", "outer", forestParentOf)).toBe(false);
    });
  });

  describe("focusOf", () => {
    it("should keep the focus while the selection is inside it", () => {
      expect(Group.focusOf("mid1", ["s2"], forestParentOf)).toBe("mid1");
      expect(Group.focusOf("mid1", ["s6", "l1"], forestParentOf)).toBe("mid1");
    });

    it("should leave the focus when the selection takes its box", () => {
      expect(Group.focusOf("mid1", ["mid1", "s2"], forestParentOf)).toBeNull();
    });

    it("should leave the focus when the selection is outside it", () => {
      expect(Group.focusOf("mid1", ["l1"], forestParentOf)).toBeNull();
      expect(Group.focusOf("mid1", [], forestParentOf)).toBeNull();
      expect(Group.focusOf(null, ["s2"], forestParentOf)).toBeNull();
    });
  });

  describe("retargetMoves", () => {
    const retarget = (
      moves: Diagram.Move[],
      selected: string[] = [],
      focus: string | null = null,
    ) =>
      Group.retargetMoves({
        moves,
        nodes: forestNodes,
        parentOf: forestParentOf,
        selected: new Set(selected),
        focus,
      });

    it("should move the outermost group of a member that no selection holds", () => {
      expect(retarget([move("s6", 7, 8)])).toEqual([move("outer", 1, 2)]);
    });

    it("should move the outermost selected group around the member", () => {
      const selected = Group.withMembers(["mid1"], forestParentOf);
      expect(retarget([move("s6", 7, 8)], selected)).toEqual([move("mid1", 11, 12)]);
    });

    it("should move the group of a member selected without it outside a focus", () => {
      expect(retarget([move("s6", 7, 8)], ["s6"])).toEqual([move("outer", 1, 2)]);
    });

    it("should move a selected junction alone outside a focus", () => {
      const tee = node(
        "t",
        5,
        5,
        "outer",
        schematic.nodeConfigZ.parse({
          variant: "symbol",
          spec: { type: "builtin", name: "cross_junction" },
          orientation: "left",
        }),
      );
      expect(
        Group.retargetMoves({
          moves: [move("t", 9, 9)],
          nodes: [...forestNodes, tee],
          parentOf: Group.buildParentOf([...forestNodes, tee]),
          selected: new Set(["t"]),
          focus: null,
        }),
      ).toEqual([move("t", 9, 9)]);
    });

    it("should move a selected group by itself outside a focus", () => {
      const selected = Group.withMembers(["mid1"], forestParentOf);
      expect(retarget([move("mid1", 11, 12)], selected)).toEqual([
        move("mid1", 11, 12),
      ]);
    });

    it("should keep the fitted coil and vessel walls together while a focused agitator moves alone", () => {
      const nodes = [
        group("outer"),
        node("assembly", 5, 5, "outer", { ...groupConfig(), assembly: true }),
        node(
          "tank",
          21,
          21,
          "assembly",
          schematic.nodeConfigZ.parse({ variant: "tank" }),
        ),
        node(
          "jacket",
          5,
          5,
          "assembly",
          schematic.nodeConfigZ.parse({
            variant: "tank",
            jacketCoverage: 75,
          }),
        ),
        node(
          "coil",
          25,
          25,
          "assembly",
          schematic.nodeConfigZ.parse({
            variant: "symbol",
            spec: { type: "builtin", name: "immersion_coil" },
          }),
        ),
        node(
          "drive",
          30,
          30,
          "assembly",
          schematic.nodeConfigZ.parse({
            variant: "symbol",
            spec: { type: "builtin", name: "agitator" },
          }),
        ),
      ];
      const drag = (key: string, focus: string | null) =>
        Group.retargetMoves({
          moves: [move(key, 40, 40)],
          nodes,
          parentOf: Group.buildParentOf(nodes),
          selected: new Set([key]),
          focus,
        });
      expect(drag("drive", null)).toEqual([move("outer", 10, 10)]);
      expect(drag("drive", "outer")).toEqual([move("assembly", 15, 15)]);
      expect(drag("drive", "assembly")).toEqual([move("drive", 40, 40)]);
      expect(drag("coil", "assembly")).toEqual([move("assembly", 20, 20)]);
      expect(drag("tank", "assembly")).toEqual([move("assembly", 24, 24)]);
      expect(drag("jacket", "assembly")).toEqual([move("assembly", 40, 40)]);
    });

    it("should move a member alone inside its focus", () => {
      expect(retarget([move("s6", 7, 8)], ["s6"], "inner1")).toEqual([
        move("s6", 7, 8),
      ]);
    });

    it("should move the group under the focus that holds the member", () => {
      expect(retarget([move("s6", 7, 8)], ["inner1"], "mid1")).toEqual([
        move("inner1", 21, 22),
      ]);
    });

    it("should let the move of a group win over the moves of its members", () => {
      expect(retarget([move("outer", 1, 1), move("s1", 9, 9)])).toEqual([
        move("outer", 1, 1),
      ]);
    });

    it("should move a group once for two of its members", () => {
      expect(retarget([move("s8", 9, 9), move("s9", 10, 10)])).toEqual([
        move("side", 41, 41),
      ]);
    });

    it("should pass the move of a loose symbol through", () => {
      expect(retarget([move("l1", 1, 1)])).toEqual([move("l1", 1, 1)]);
    });
  });

  describe("refitBoxes", () => {
    const { PADDING, TOP_PADDING } = Node.GroupBox;

    it("should move the box of a moved member to the top left of its members", () => {
      const moveS8 = schematic.setNodePosition({
        key: "s8",
        position: { x: 20, y: 0 },
      });
      expect(Group.refitBoxes(doc(forestNodes), [moveS8])).toEqual([
        moveS8,
        schematic.setNodePosition({
          key: "side",
          position: { x: 9 - PADDING, y: -TOP_PADDING },
        }),
      ]);
    });

    it("should refit each box above the moved member in turn", () => {
      const moveS6 = schematic.setNodePosition({ key: "s6", position: { x: 0, y: 0 } });
      const actions = Group.refitBoxes(doc(forestNodes), [moveS6]);
      expect(
        actions.map((a) => (a.type === "set_node_position" ? a.setNodePosition : null)),
      ).toEqual([
        { key: "s6", position: { x: 0, y: 0 } },
        { key: "inner1", position: { x: -PADDING, y: -TOP_PADDING } },
        { key: "mid1", position: { x: -2 * PADDING, y: -2 * TOP_PADDING } },
        { key: "outer", position: { x: -3 * PADDING, y: -3 * TOP_PADDING } },
      ]);
    });

    it("should not refit a box that moves in the same batch", () => {
      const input = [
        schematic.setNodePosition({ key: "side", position: { x: 50, y: 50 } }),
        schematic.setNodePosition({ key: "s8", position: { x: 18, y: 18 } }),
      ];
      expect(Group.refitBoxes(doc(forestNodes), input)).toEqual(input);
    });

    it("should return batches that touch no group unchanged", () => {
      const input = [schematic.removeNode({ key: "l1" })];
      expect(Group.refitBoxes(doc(forestNodes), input)).toBe(input);
    });

    const refitPositions = (actions: schematic.Action[]) =>
      actions.flatMap((a) =>
        a.type === "set_node_position" ? [a.setNodePosition] : [],
      );

    it("should refit the box a node leaves and the box it joins", () => {
      // s8 leaves side for mid2, which holds s4 and s5 at 4 and 5. Then outer fits the
      // new place of mid2.
      const input = [schematic.set({ path: ["nodes", "s8", "parent"], value: "mid2" })];
      expect(refitPositions(Group.refitBoxes(doc(forestNodes), input))).toEqual([
        { key: "mid2", position: { x: 4 - PADDING, y: 4 - TOP_PADDING } },
        { key: "side", position: { x: 9 - PADDING, y: 9 - TOP_PADDING } },
        { key: "outer", position: { x: 4 - 2 * PADDING, y: 4 - 2 * TOP_PADDING } },
      ]);
    });

    it("should refit a box that a node leaves for the top level", () => {
      const input = [schematic.remove({ path: ["nodes", "s8"], key: "parent" })];
      expect(refitPositions(Group.refitBoxes(doc(forestNodes), input))).toEqual([
        { key: "side", position: { x: 9 - PADDING, y: 9 - TOP_PADDING } },
      ]);
    });

    it("should refit a box from its new members, innermost first", () => {
      // l1 at 50 joins inner1, deep inside outer, and leaves no box behind.
      const input = [
        schematic.set({ path: ["nodes", "l1", "parent"], value: "inner1" }),
      ];
      expect(
        refitPositions(Group.refitBoxes(doc(forestNodes), input)).map((p) => p.key),
      ).toEqual(["inner1", "mid1", "outer"]);
    });

    it("should not refit a box that the batch removes", () => {
      const input = [
        schematic.set({ path: ["nodes", "s8", "parent"], value: "mid2" }),
        schematic.set({ path: ["nodes", "s9", "parent"], value: "mid2" }),
        schematic.removeNode({ key: "side" }),
      ];
      expect(
        refitPositions(Group.refitBoxes(doc(forestNodes), input)).map((p) => p.key),
      ).toEqual(["mid2", "outer"]);
    });

    it("should refit the boxes above a box that the batch removes", () => {
      // s6 and s7 leave inner1 for the top level, and inner1 goes away, so mid1 now
      // holds only s2 and s3, and outer fits the new place of mid1.
      const input = [
        schematic.remove({ path: ["nodes", "s6"], key: "parent" }),
        schematic.remove({ path: ["nodes", "s7"], key: "parent" }),
        schematic.removeNode({ key: "inner1" }),
      ];
      expect(refitPositions(Group.refitBoxes(doc(forestNodes), input))).toEqual([
        { key: "mid1", position: { x: 2 - PADDING, y: 2 - TOP_PADDING } },
        { key: "outer", position: { x: 2 - 2 * PADDING, y: 2 - 2 * TOP_PADDING } },
      ]);
    });

    it("should refit a box whose member the batch removes", () => {
      const nodes = [
        group("g", -PADDING, -TOP_PADDING),
        node("a", 0, 0, "g"),
        node("b", 100, 100, "g"),
      ];
      const input = [schematic.removeNode({ key: "a" })];
      expect(refitPositions(Group.refitBoxes(doc(nodes), input))).toEqual([
        { key: "g", position: { x: 100 - PADDING, y: 100 - TOP_PADDING } },
      ]);
    });

    it("should refit the box that takes the members of a removed box", () => {
      // Removing inner puts a and b in outer, which then fits b and c.
      const nodes = [
        group("outer", -2 * PADDING, -2 * TOP_PADDING),
        group("inner", -PADDING, -TOP_PADDING, "outer"),
        node("a", 0, 0, "inner"),
        node("b", 50, 50, "inner"),
        node("c", 20, 20, "outer"),
      ];
      const input = [
        schematic.removeNode({ key: "inner" }),
        schematic.removeNode({ key: "a" }),
      ];
      expect(refitPositions(Group.refitBoxes(doc(nodes), input))).toEqual([
        { key: "outer", position: { x: 20 - PADDING, y: 20 - TOP_PADDING } },
      ]);
    });

    describe("a change of the config", () => {
      const row = schematic.groupLayoutZ.parse({ type: "row" });
      const nodes = [
        group("outer", -2 * PADDING, -2 * TOP_PADDING),
        group("g", -PADDING, -TOP_PADDING, "outer"),
        node("a", 0, 0, "g"),
      ];
      const set = (field: string, value: unknown): schematic.Action =>
        schematic.set({ path: ["nodes", "g", "config", field], value });

      it("should refit to a new padding, and the box around it", () => {
        const input = [set("padding", Node.GroupBox.evenly(5))];
        expect(refitPositions(Group.refitBoxes(doc(nodes), input))).toEqual([
          { key: "g", position: { x: -5, y: -5 } },
          { key: "outer", position: { x: -5 - PADDING, y: -5 - TOP_PADDING } },
        ]);
      });

      it("should not refit when the padding stays", () => {
        const input = [set("borderRadius", 4)];
        expect(Group.refitBoxes(doc(nodes), input)).toBe(input);
      });

      it("should refit to the padding that a fill brings", () => {
        const plain = [
          node("g", 0, 0, undefined, Node.GroupBox.createConfig()),
          node("a", 0, 0, "g"),
        ];
        const fill = { type: "fixed", value: color.construct("#ff0000") };
        expect(
          refitPositions(Group.refitBoxes(doc(plain), [set("fillColor", fill)])),
        ).toEqual([{ key: "g", position: { x: -16, y: -16 } }]);
      });

      it("should not refit a group with a layout, and refit the box around it", () => {
        const laidOut = [
          group("outer", -2 * PADDING, -2 * TOP_PADDING),
          node(
            "g",
            0,
            -18,
            "outer",
            Node.GroupBox.createConfig({
              layout: row,
              padding: Node.GroupBox.evenly(0),
            }),
          ),
          node("a", 0, 0, "g"),
        ];
        const input = [
          schematic.setNodePosition({ key: "a", position: { x: 0, y: 4 } }),
        ];
        expect(refitPositions(Group.refitBoxes(doc(laidOut), input)).slice(1)).toEqual([
          { key: "outer", position: { x: -PADDING, y: -18 - TOP_PADDING } },
        ]);
      });
    });

    it("should not refit a box that the batch adds", () => {
      const result = Group.createActions({
        selected: ["l1", "l2"],
        nodes: forestNodes,
      });
      assert(result != null);
      expect(Group.refitBoxes(doc(forestNodes), result.actions)).toEqual(
        result.actions,
      );
    });
  });

  describe("canUngroup", () => {
    it("should allow a selection that includes a group", () => {
      expect(Group.canUngroup(["l1", "mid2", "s4"], forest)).toEqual(true);
    });

    it("should reject members selected without their groups", () => {
      expect(Group.canUngroup(["s6", "s7", "s2", "s9"], forest)).toEqual(false);
    });

    it("should reject a selection with no groups", () => {
      expect(Group.canUngroup(["l1", "l2"], forest)).toEqual(false);
    });
  });

  describe("ungroupActions", () => {
    it("should remove a selected group and free its members", () => {
      const result = Group.ungroupActions(
        Group.withMembers(["side"], forestParentOf),
        forestNodes,
      );
      expect(result?.actions).toEqual([schematic.removeNode({ key: "side" })]);
      expect(result?.freed).toEqual(["s8", "s9"]);
    });

    it("should target a selected member's immediate group", () => {
      const result = Group.ungroupActions(["s6"], forestNodes);
      expect(result?.actions).toEqual([schematic.removeNode({ key: "inner1" })]);
      expect(result?.freed).toEqual(["s6", "s7"]);
    });

    it("should remove only the outermost group of a closed selection", () => {
      const result = Group.ungroupActions(
        Group.withMembers(["outer"], forestParentOf),
        forestNodes,
      );
      expect(result?.actions).toEqual([schematic.removeNode({ key: "outer" })]);
      expect(result?.freed).toEqual([
        "mid1",
        "mid2",
        "s1",
        "inner1",
        "s6",
        "s7",
        "s2",
        "s3",
        "s4",
        "s5",
      ]);
    });

    it("should promote a removed middle group's members into its parent", () => {
      const result = Group.ungroupActions(
        Group.withMembers(["mid1"], forestParentOf),
        forestNodes,
      );
      expect(result?.actions).toEqual([schematic.removeNode({ key: "mid1" })]);
      expect(result?.freed).toEqual(["inner1", "s2", "s3", "s6", "s7"]);
      const parentOf = Group.buildParentOf(reduce(forestNodes, result?.actions ?? []));
      expect(parentOf.get("inner1")).toEqual("outer");
      expect(parentOf.get("s2")).toEqual("outer");
      expect(parentOf.get("s6")).toEqual("inner1");
    });

    it("should peel a chain one layer per ungroup", () => {
      let nodes = forestNodes;
      let selected = Group.withMembers(["outer"], forestParentOf);
      const layers: string[][] = [];
      while (layers.length < 3) {
        const result = Group.ungroupActions(selected, nodes);
        expect(result).not.toBeNull();
        if (result == null) break;
        layers.push(
          result.actions.flatMap((a) =>
            a.type === "remove_node" ? [a.removeNode.key] : [],
          ),
        );
        nodes = reduce(nodes, result.actions);
        selected = result.freed;
      }
      expect(layers).toEqual([["outer"], ["mid1", "mid2"], ["inner1"]]);
      expect(Group.ungroupActions(selected, nodes)).toBeNull();
    });

    it("should return null when the selection touches no group", () => {
      expect(Group.ungroupActions(["l1", "l2"], forestNodes)).toBeNull();
    });
  });

  describe("grouping cycle", () => {
    it("should release members on ungroup and reclaim them on regroup", () => {
      let nodes = [group("g"), node("a", 0, 0, "g"), node("b", 50, 50, "g")];
      const ungrouped = Group.ungroupActions(["g", "a", "b"], nodes);
      nodes = reduce(nodes, ungrouped?.actions ?? []);
      expect(Group.buildParentOf(nodes).has("a")).toEqual(false);
      const regrouped = Group.createActions({ selected: ["a", "b"], nodes });
      const action = regrouped?.actions[0];
      assert(action?.type === "set_node");
      nodes = reduce(nodes, regrouped?.actions ?? []);
      expect(Group.buildParentOf(nodes).get("a")).toEqual(action.setNode.node.key);
    });

    it("should keep an inner group's members after the outer ungroups", () => {
      const nodes = [
        group("outer"),
        group("inner", 0, 0, "outer"),
        node("c", 0, 0, "outer"),
        node("a", 0, 0, "inner"),
      ];
      const result = Group.ungroupActions(
        Group.withMembers(["outer"], Group.buildParentOf(nodes)),
        nodes,
      );
      const parentOf = Group.buildParentOf(reduce(nodes, result?.actions ?? []));
      expect(parentOf.get("a")).toEqual("inner");
      expect(parentOf.has("inner")).toEqual(false);
    });
  });
  describe("containers", () => {
    const WALL: schematic.Wall = {
      kind: "sealed",
      outline: { type: "builtin", name: "outline_can" },
      dimensions: { width: 200, height: 100 },
    };
    const container = (
      key: string,
      x = 0,
      y = 0,
      parent?: string,
      wall: schematic.Wall = WALL,
    ): schematic.Node => node(key, x, y, parent, Node.GroupBox.createConfig({ wall }));
    // A part 20 by 20 pixels, so its center sits 10 past its position.
    const centerOf =
      (nodes: readonly schematic.Node[]) =>
      (key: string): { x: number; y: number } | null => {
        const n = nodes.find((m) => m.key === key);
        return n == null ? null : { x: n.position.x + 10, y: n.position.y + 10 };
      };

    const notDrawn: Group.BoxOf = () => null;

    const laidOut = (key: string, x = 0, y = 0, parent?: string): schematic.Node =>
      node(
        key,
        x,
        y,
        parent,
        Node.GroupBox.createConfig({
          layout: { type: "row", gap: 10, align: "start" },
        }),
      );

    // Each group draws 100 by 100 pixels, 20 of them over its position at the origin.
    const drawn: Group.BoxOf = () =>
      spatial.construct({ x: 0, y: -20 }, { width: 100, height: 100 });

    const junction = schematic.nodeConfigZ.parse({
      variant: "symbol",
      spec: { type: "builtin", name: "cross_junction" },
    });
    const tee = (key: string, x: number, y: number, parent?: string): schematic.Node =>
      node(key, x, y, parent, junction);

    describe("containerAt", () => {
      it("should return the container whose wall holds the point", () => {
        const nodes = [container("c", 100, 100)];
        expect(Group.containerAt(nodes, { x: 150, y: 150 }, notDrawn)).toBe("c");
        expect(Group.containerAt(nodes, { x: 301, y: 150 }, notDrawn)).toBeNull();
      });

      it("should hold a point on the wall itself", () => {
        expect(
          Group.containerAt([container("c", 0, 0)], { x: 200, y: 100 }, notDrawn),
        ).toBe("c");
      });

      it("should pick the nearest of nested containers", () => {
        const outer: schematic.Wall = {
          ...WALL,
          dimensions: { width: 400, height: 400 },
        };
        const nodes = [
          container("outer", 0, 0, undefined, outer),
          container("inner", 50, 50, "outer"),
        ];
        expect(Group.containerAt(nodes, { x: 100, y: 100 }, notDrawn)).toBe("inner");
        expect(Group.containerAt(nodes, { x: 300, y: 300 }, notDrawn)).toBe("outer");
      });

      it("should pick the smaller of two overlapping containers at one depth", () => {
        const big: schematic.Wall = {
          ...WALL,
          dimensions: { width: 300, height: 300 },
        };
        const nodes = [
          container("big", 0, 0, undefined, big),
          container("small", 10, 10),
        ];
        expect(Group.containerAt(nodes, { x: 50, y: 50 }, notDrawn)).toBe("small");
      });

      it("should not put a container inside itself or a container it holds", () => {
        const nodes = [container("outer"), container("inner", 10, 10, "outer")];
        expect(
          Group.containerAt(nodes, { x: 50, y: 50 }, notDrawn, "outer"),
        ).toBeNull();
        expect(Group.containerAt(nodes, { x: 50, y: 50 }, notDrawn, "inner")).toBe(
          "outer",
        );
      });

      it("should not take a group box with no wall as a container", () => {
        expect(Group.containerAt([group("g")], { x: 0, y: 0 }, notDrawn)).toBeNull();
      });

      it("should not take a locked container, which acts as the canvas", () => {
        const nodes = [{ ...container("c"), locked: true }];
        expect(Group.containerAt(nodes, { x: 50, y: 50 }, notDrawn)).toBeNull();
      });

      it("should not take a container inside a locked one, but the one outside it", () => {
        const outer: schematic.Wall = {
          ...WALL,
          dimensions: { width: 400, height: 400 },
        };
        const nodes = [
          container("outer", 0, 0, undefined, outer),
          { ...container("middle", 20, 20, "outer"), locked: true },
          container("inner", 30, 30, "middle"),
        ];
        expect(Group.containerAt(nodes, { x: 50, y: 50 }, notDrawn)).toBe("outer");
      });

      it("should take a point inside the drawn box of a group with a layout", () => {
        const nodes = [laidOut("g")];
        const at = { x: 10, y: -10 };
        expect(Group.containerAt(nodes, at, drawn)).toBe("g");
        expect(Group.containerAt(nodes, { x: 10, y: -21 }, drawn)).toBeNull();
        expect(Group.containerAt(nodes, at, notDrawn)).toBeNull();
      });

      it("should pick the group inside another one", () => {
        const nodes = [laidOut("outer"), laidOut("inner", 0, 0, "outer")];
        expect(Group.containerAt(nodes, { x: 5, y: 5 }, drawn)).toBe("inner");
        expect(Group.containerAt(nodes, { x: 5, y: 5 }, drawn, "inner")).toBe("outer");
      });
    });

    describe("settleActions", () => {
      it("should put a node dropped inside a container in it", () => {
        const nodes = [container("c"), node("v", 50, 40)];
        expect(
          Group.settleActions({
            nodes,
            moved: ["v"],
            centerOf: centerOf(nodes),
            boxOf: notDrawn,
          }),
        ).toEqual([schematic.set({ path: ["nodes", "v", "parent"], value: "c" })]);
      });

      it("should take a node dragged out of its container out of it", () => {
        const nodes = [container("c"), node("v", 500, 40, "c")];
        expect(
          Group.settleActions({
            nodes,
            moved: ["v"],
            centerOf: centerOf(nodes),
            boxOf: notDrawn,
          }),
        ).toEqual([schematic.remove({ path: ["nodes", "v"], key: "parent" })]);
      });

      it("should move a node dragged from one container to another", () => {
        const nodes = [container("a"), container("b", 300, 0), node("v", 350, 40, "a")];
        expect(
          Group.settleActions({
            nodes,
            moved: ["v"],
            centerOf: centerOf(nodes),
            boxOf: notDrawn,
          }),
        ).toEqual([schematic.set({ path: ["nodes", "v", "parent"], value: "b" })]);
      });

      it("should leave a node that stays inside its container", () => {
        const nodes = [container("c"), node("v", 40, 40, "c")];
        expect(
          Group.settleActions({
            nodes,
            moved: ["v"],
            centerOf: centerOf(nodes),
            boxOf: notDrawn,
          }),
        ).toEqual([]);
      });

      it("should leave the members of a group that is not a container", () => {
        const nodes = [container("c"), group("g", 500, 500), node("v", 40, 40, "g")];
        expect(
          Group.settleActions({
            nodes,
            moved: ["v"],
            centerOf: centerOf(nodes),
            boxOf: notDrawn,
          }),
        ).toEqual([]);
      });

      it("should put a group dropped inside a container in it", () => {
        const nodes = [container("c"), group("g", 30, 30), node("v", 50, 50, "g")];
        expect(
          Group.settleActions({
            nodes,
            moved: ["g", "v"],
            centerOf: centerOf(nodes),
            boxOf: notDrawn,
          }),
        ).toEqual([schematic.set({ path: ["nodes", "g", "parent"], value: "c" })]);
      });

      it("should keep the members of a container that moves with it", () => {
        const nodes = [container("c", 400, 0), node("v", 410, 10, "c")];
        expect(
          Group.settleActions({
            nodes,
            moved: ["c", "v"],
            centerOf: centerOf(nodes),
            boxOf: notDrawn,
          }),
        ).toEqual([]);
      });

      it("should keep a member that moves with its container onto a smaller one", () => {
        const big: schematic.Wall = {
          ...WALL,
          dimensions: { width: 300, height: 300 },
        };
        const nodes = [
          container("big", 0, 0, undefined, big),
          node("v", 50, 50, "big"),
          container("small", 40, 40),
        ];
        expect(
          Group.settleActions({
            nodes,
            moved: ["big", "v"],
            centerOf: centerOf(nodes),
            boxOf: notDrawn,
          }),
        ).toEqual([]);
      });

      it("should keep a member that a shrunk container left outside its wall", () => {
        const nodes = [container("c", 0, 0), node("v", 400, 40, "c")];
        expect(
          Group.settleActions({
            nodes,
            moved: ["c", "v"],
            centerOf: centerOf(nodes),
            boxOf: notDrawn,
          }),
        ).toEqual([]);
      });

      it("should skip a node with no size yet", () => {
        const nodes = [container("c"), node("v", 50, 40)];
        expect(
          Group.settleActions({
            nodes,
            moved: ["v"],
            centerOf: () => null,
            boxOf: notDrawn,
          }),
        ).toEqual([]);
      });

      it("should put a node dropped in a group with a layout in it", () => {
        const nodes = [laidOut("g"), node("v", 30, 10)];
        const params = { nodes, moved: ["v"], centerOf: centerOf(nodes), boxOf: drawn };
        const joins = [schematic.set({ path: ["nodes", "v", "parent"], value: "g" })];
        expect(Group.settleActions(params)).toEqual(joins);
        expect(Group.settleActions({ ...params, held: true })).toEqual(joins);
      });

      it("should take a node dragged out of a group with a layout out of it", () => {
        const nodes = [laidOut("g"), node("v", 300, 10, "g")];
        const params = { nodes, moved: ["v"], centerOf: centerOf(nodes), boxOf: drawn };
        const leaves = [schematic.remove({ path: ["nodes", "v"], key: "parent" })];
        expect(Group.settleActions({ ...params, held: true })).toEqual(leaves);
      });

      it("should wait for the drop to put a held node in a container", () => {
        const nodes = [container("c"), node("v", 50, 40)];
        const params = { nodes, moved: ["v"], centerOf: centerOf(nodes), boxOf: drawn };
        expect(Group.settleActions({ ...params, held: true })).toEqual([]);
      });

      it("should not put a tee in a layout or take it out of one", () => {
        const outside = [laidOut("g"), tee("t", 30, 10)];
        const inside = [laidOut("g"), tee("t", 300, 10, "g")];
        for (const nodes of [outside, inside]) {
          const params = {
            nodes,
            moved: ["t"],
            centerOf: centerOf(nodes),
            boxOf: drawn,
          };
          expect(Group.settleActions(params)).toEqual([]);
        }
      });
    });

    describe("convertActions", () => {
      const size = { width: 200, height: 100 };

      it("should give a group its wall in place and keep its members", () => {
        const nodes = [group("g", 0, 0), node("a", 20, 40, "g")];
        expect(
          Group.convertActions({ nodes, key: "g", size, centerOf: centerOf(nodes) }),
        ).toEqual([
          schematic.set({
            path: ["nodes", "g", "config", "wall"],
            value: {
              kind: "scope",
              outline: { type: "builtin", name: "outline_box" },
              dimensions: size,
            },
          }),
        ]);
      });

      it("should turn a box into a container that keeps its name", () => {
        const nodes = [{ ...node("b", 10, 10), name: "Skid" }];
        const actions = Group.convertActions({
          nodes,
          key: "b",
          size,
          centerOf: centerOf(nodes),
        });
        assert(actions?.[0].type === "set_node");
        expect(actions).toHaveLength(1);
        expect(actions[0].setNode.node).toMatchObject({
          key: "b",
          name: "Skid",
          position: { x: 10, y: 10 },
          zIndex: -1,
          config: { variant: "group_box", wall: { dimensions: size } },
        });
      });

      it("should take in the nodes beside it whose centers it holds", () => {
        const nodes = [
          node("b"),
          node("inside", 50, 40),
          node("outside", 500, 40),
          node("held", 60, 40, "g"),
          group("g", 500, 500),
        ];
        const actions = Group.convertActions({
          nodes,
          key: "b",
          size,
          centerOf: centerOf(nodes),
        });
        expect(actions?.slice(1)).toEqual([
          schematic.set({ path: ["nodes", "inside", "parent"], value: "b" }),
        ]);
      });

      it("should not convert a container or another node", () => {
        const nodes = [
          container("c"),
          node(
            "v",
            0,
            0,
            undefined,
            schematic.nodeConfigZ.parse({ variant: "readout" }),
          ),
        ];
        expect(
          Group.convertActions({ nodes, key: "c", size, centerOf: centerOf(nodes) }),
        ).toBeNull();
        expect(
          Group.convertActions({ nodes, key: "v", size, centerOf: centerOf(nodes) }),
        ).toBeNull();
        expect(
          Group.convertActions({ nodes, key: "gone", size, centerOf: centerOf(nodes) }),
        ).toBeNull();
      });
    });

    describe("refitBoxes", () => {
      it("should not refit a container whose member moves", () => {
        const nodes = [container("c"), node("v", 40, 40, "c")];
        const input = [
          schematic.setNodePosition({ key: "v", position: { x: 80, y: 60 } }),
        ];
        expect(Group.refitBoxes(doc(nodes), input)).toEqual(input);
      });

      it("should not refit a group that the batch gives a wall", () => {
        const nodes = [group("g", 0, 0), node("a", 20, 40, "g"), node("b", 90, 40)];
        const input = [
          schematic.set({
            path: ["nodes", "g", "config", "wall"],
            value: WALL,
          }),
          schematic.set({ path: ["nodes", "b", "parent"], value: "g" }),
        ];
        expect(Group.refitBoxes(doc(nodes), input)).toEqual(input);
      });

      it("should refit a group whose wall the batch removes", () => {
        const nodes = [container("c", 0, 0), node("a", 20, 40, "c")];
        const input = [
          schematic.remove({ path: ["nodes", "c", "config"], key: "wall" }),
          schematic.setNodePosition({ key: "a", position: { x: 30, y: 60 } }),
        ];
        expect(Group.refitBoxes(doc(nodes), input).at(-1)).toEqual(
          schematic.setNodePosition({
            key: "c",
            position: { x: 30, y: 60 },
          }),
        );
      });
    });
  });
});
