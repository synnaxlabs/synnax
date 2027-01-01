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
import { describe, expect, it, vi } from "vitest";

import { Arrange } from "@/schematic/arrange";
import { Diagram } from "@/vis/diagram";

const SIZE = { width: 40, height: 40 };
// A label above a symbol, which the canvas draws outside the box of the symbol.
const LABEL_HEIGHT = 10;

interface NodeInput {
  position?: xy.XY;
  orientation?: location.Outer;
  parent?: string;
  locked?: boolean;
  variant?: "symbol" | "group_box";
  layout?: schematic.GroupLayout;
}

const createNode = (
  key: string,
  {
    position = xy.ZERO,
    orientation = "left",
    variant = "symbol",
    layout,
    ...rest
  }: NodeInput = {},
): schematic.Node =>
  schematic.nodeZ.parse({
    key,
    position,
    ...rest,
    config:
      variant === "symbol"
        ? { variant, spec: { type: "builtin", name: "valve" }, orientation }
        : { variant, layout },
  });

interface SelectInput extends Partial<Arrange.SelectParams> {
  /** The symbols with a label above them. */
  labeled?: string[];
}

const select = (
  nodes: schematic.Node[],
  { labeled = [], handleError = vi.fn(), ...params }: SelectInput = {},
) => {
  const doc = schematic.schematicZ.parse({ name: "doc", nodes });
  const selection = Arrange.select({
    doc,
    keys: nodes.map(({ key }) => key),
    layoutOf: (key, position, labels) => {
      const lift = labels && labeled.includes(key) ? LABEL_HEIGHT : 0;
      const dims = { width: SIZE.width, height: SIZE.height + lift };
      return new Diagram.NodeLayout(
        key,
        box.construct(xy.translateY(position, -lift), dims),
        [],
      );
    },
    handleError,
    ...params,
  });
  const positionsAfter = (actions: schematic.Action[]): Record<string, xy.XY> =>
    Object.fromEntries(
      schematic
        .reduceAll(doc, actions)
        .next.nodes.map(({ key, position }) => [key, position]),
    );
  return { selection, positionsAfter };
};

describe("Arrange", () => {
  const A = createNode("a", { position: { x: 0, y: 0 } });
  const B = createNode("b", { position: { x: 100, y: 30 } });
  const C = createNode("c", { position: { x: 260, y: 90 } });

  describe("anchor", () => {
    it("should keep the pointed symbol still", () => {
      const { selection, positionsAfter } = select([A, B], { pointed: "b" });
      expect(positionsAfter(selection.run("alignTop"))).toEqual({
        a: { x: 0, y: 30 },
        b: { x: 100, y: 30 },
      });
    });

    it("should align to a locked symbol, which does not move", () => {
      const locked = createNode("b", { position: { x: 100, y: 30 }, locked: true });
      const { selection, positionsAfter } = select([A, locked]);
      expect(positionsAfter(selection.run("alignTop"))).toEqual({
        a: { x: 0, y: 30 },
        b: { x: 100, y: 30 },
      });
    });
  });

  describe("a group with a layout", () => {
    const layout: schematic.GroupLayout = { type: "row", gap: 10, align: "start" };
    const group = createNode("g", { variant: "group_box", layout });
    const parts = ["a", "b", "c"].map((key, i) =>
      createNode(key, { position: { x: 50 * i, y: 9 * i }, parent: "g" }),
    );
    const nodes = [group, ...parts, createNode("d", { position: { x: 300, y: 70 } })];

    it("should align and space none of its parts", () => {
      const { selection } = select(nodes, { keys: ["a", "b", "c"] });
      expect(selection.run("alignLeft")).toEqual([]);
      expect(selection.run("alignMiddle")).toEqual([]);
      expect(selection.run("spaceAcross")).toEqual([]);
      expect(selection.setGap("x", 40)).toEqual([]);
      expect(selection.beginSpread("x")(20).actions).toEqual([]);
    });

    it("should align the group as a whole", () => {
      const { selection } = select(nodes, { keys: ["g", "a", "b", "c", "d"] });
      expect(selection.run("alignBottom")).toEqual([
        schematic.setNodePosition({ key: "g", position: { x: 0, y: 70 } }),
        schematic.setNodePosition({ key: "d", position: { x: 300, y: 70 } }),
      ]);
    });
  });

  describe("setGap", () => {
    it("should count a label in the gap and put its symbol back under it", () => {
      const { selection, positionsAfter } = select([A, B], { labeled: ["b"] });
      expect(positionsAfter(selection.setGap("y", 20))).toEqual({
        a: { x: 0, y: 0 },
        b: { x: 100, y: 40 + 20 + LABEL_HEIGHT },
      });
    });
  });

  describe("beginSpread", () => {
    it("should change every gap from the average gap", () => {
      const { selection, positionsAfter } = select([A, B, C]);
      // The gaps are 60 and 120.
      const { gap, actions } = selection.beginSpread("x")(100);
      expect(gap).toBe(190);
      expect(positionsAfter(actions)).toEqual({
        a: { x: 0, y: 0 },
        b: { x: 230, y: 30 },
        c: { x: 460, y: 90 },
      });
    });
  });

  describe("rotate", () => {
    it("should turn a symbol in place when it is the only one that can move", () => {
      const { selection } = select([A]);
      const actions = selection.run("rotateRight");
      expect(actions).toEqual(selection.run("rotateEachRight"));
      expect(actions).toHaveLength(1);
    });

    it("should turn the selection together when two can move", () => {
      const { selection } = select([A, B]);
      const actions = selection.run("rotateRight");
      expect(actions).toEqual(selection.run("rotateTogetherRight"));
      expect(actions.map(({ type }) => type)).toEqual([
        "set_node_position",
        "set_node_position",
        "set",
        "set",
      ]);
    });
  });

  describe("a symbol that the canvas does not draw", () => {
    const layoutOf: Arrange.SelectParams["layoutOf"] = (key, position) => {
      if (key === "b") throw new Error("not drawn");
      return new Diagram.NodeLayout(key, box.construct(position, SIZE), []);
    };

    it("should report the symbol and still move the rest", () => {
      const handleError = vi.fn();
      const { selection, positionsAfter } = select([A, B, C], {
        layoutOf,
        handleError,
      });
      expect(positionsAfter(selection.run("alignTop"))).toMatchObject({
        b: { x: 100, y: 30 },
        c: { x: 260, y: 0 },
      });
      expect(handleError).toHaveBeenCalledExactlyOnceWith(
        new Error("not drawn"),
        "Failed to align symbols",
      );
    });

    it("should show no shared gap and report nothing", () => {
      const handleError = vi.fn();
      const { selection } = select([A, B, C], { layoutOf, handleError });
      expect(selection.sharedGaps()).toEqual(Arrange.NO_GAPS);
      expect(handleError).not.toHaveBeenCalled();
    });
  });
});
