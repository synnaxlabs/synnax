// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { color, type dimensions } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";

const { createConfig } = Node.GroupBox;

const RED = { type: "fixed", value: color.construct("#ff0000") } as const;
const ROW = schematic.groupLayoutZ.parse({ type: "row", gap: 10 });
const COLUMN = schematic.groupLayoutZ.parse({ type: "column", gap: 10 });

const TEE = {
  variant: "symbol",
  spec: { type: "builtin", name: "t_junction" },
} as const;

type NodeInput = z.input<typeof schematic.nodeZ>;
type Extra = Partial<Pick<NodeInput, "parent" | "config" | "name">>;

const part = (
  key: string,
  x: number,
  y: number,
  { config = { variant: "box" }, ...extra }: Extra = {},
): NodeInput => ({ key, position: { x, y }, config, ...extra });

const group = (
  key: string,
  x: number,
  y: number,
  fields: Parameters<typeof createConfig>[0] = {},
  parent?: string,
): NodeInput => part(key, x, y, { config: createConfig(fields), parent });

const doc = (...nodes: NodeInput[]): schematic.Schematic =>
  schematic.schematicZ.parse({
    key: "6e7c9f5a-6c1b-4f5e-9d3b-0c8d8c9c0f11",
    name: "Test",
    nodes,
  });

const SQUARE: dimensions.Dimensions = { width: 40, height: 40 };

const REST: Group.Drawn = { size: SQUARE, above: 0, below: 0, left: 0, right: 0 };

// drawn draws each node as a square, but for the ones given.
const drawn =
  (others: Record<string, Partial<Group.Drawn> | null> = {}): Group.DrawnOf =>
  (key) =>
    others[key] === null ? null : { ...REST, ...others[key] };

const at = (key: string, x: number, y: number): schematic.Action =>
  schematic.setNodePosition({ key, position: { x, y } });

const join = (key: string, parent: string): schematic.Action =>
  schematic.set({ path: ["nodes", key, "parent"], value: parent });

const placesOf = (
  s: schematic.Schematic,
  actions: schematic.Action[],
): Record<string, [number, number]> =>
  Object.fromEntries(
    schematic
      .reduceAll(s, actions)
      .next.nodes.map(({ key, position: { x, y } }) => [key, [x, y]]),
  );

interface RunOptions extends Partial<Pick<Group.LayOutParams, "drawnOf" | "held">> {}

const run = (
  s: schematic.Schematic,
  actions: schematic.Action[],
  { drawnOf = drawn(), held }: RunOptions = {},
) => placesOf(s, Group.layOut({ current: s, actions, drawnOf, held }));

// A row of three squares in a group at the origin.
const row = (...rest: NodeInput[]): schematic.Schematic =>
  doc(
    group("g", 0, 0, { layout: ROW }),
    part("a", 0, 0, { parent: "g" }),
    part("b", 50, 0, { parent: "g" }),
    part("c", 100, 0, { parent: "g" }),
    ...rest,
  );

describe("Group.layOut", () => {
  it("should measure nothing when no group has a layout", () => {
    const s = doc(group("g", 0, 0), part("a", 0, 0, { parent: "g" }));
    const drawnOf = vi.fn(drawn());
    const actions = [at("a", 5, 5)];
    expect(Group.layOut({ current: s, actions, drawnOf })).toBe(actions);
    expect(drawnOf).not.toHaveBeenCalled();
  });

  it("should measure nothing when a batch moves a group whole", () => {
    const s = row();
    const drawnOf = vi.fn(drawn());
    const actions = [at("g", 9, 9), at("a", 9, 9), at("b", 59, 9), at("c", 109, 9)];
    expect(Group.layOut({ current: s, actions, drawnOf })).toBe(actions);
    expect(drawnOf).not.toHaveBeenCalled();
  });

  it("should leave a group alone when an edit outside it applies", () => {
    const s = row(part("loose", 500, 0));
    const actions = [at("loose", 9, 9)];
    expect(Group.layOut({ current: s, actions, drawnOf: drawn() })).toBe(actions);
  });

  it("should put a part that moved in the nearest place", () => {
    expect(run(row(), [at("a", 60, 30)])).toEqual({
      g: [0, 0],
      b: [0, 0],
      a: [50, 0],
      c: [100, 0],
    });
  });

  it("should put a part back that moved too little to change places", () => {
    expect(run(row(), [at("b", 55, 12)])).toMatchObject({ a: [0, 0], b: [50, 0] });
  });

  it("should make room for a part that joins, and close up for one that leaves", () => {
    const s = row(part("m", 48, 8));
    expect(run(s, [join("m", "g")])).toMatchObject({
      a: [0, 0],
      m: [50, 0],
      b: [100, 0],
      c: [150, 0],
    });
    const leave = schematic.remove({ path: ["nodes", "a"], key: "parent" });
    expect(run(s, [leave])).toMatchObject({ a: [0, 0], b: [0, 0], c: [50, 0] });
    expect(run(s, [schematic.removeNode({ key: "b" })])).toMatchObject({ c: [50, 0] });
  });

  it("should move two parts at once, in their order", () => {
    const s = row();
    expect(run(s, [at("c", 60, 200), at("b", 10, 200)])).toMatchObject({
      b: [0, 0],
      c: [50, 0],
      a: [100, 0],
    });
  });

  it("should keep a held part under the pointer while the others make room", () => {
    const s = row();
    expect(run(s, [at("a", 60, 30)], { held: true })).toEqual({
      g: [0, 0],
      a: [60, 30],
      b: [0, 0],
      c: [100, 0],
    });
  });

  it("should keep both parts of a drag under the pointer", () => {
    expect(
      run(row(), [at("b", -100, 200), at("c", -50, 200)], { held: true }),
    ).toMatchObject({ a: [100, 0], b: [-100, 200], c: [-50, 200] });
  });

  it("should give a held part its place once a still move ends the drag", () => {
    const s = doc(
      group("g", 0, 0, { layout: ROW }),
      part("a", 60, 30, { parent: "g" }),
      part("b", 0, 0, { parent: "g" }),
      part("c", 100, 0, { parent: "g" }),
    );
    expect(run(s, [at("a", 60, 30)])).toMatchObject({ a: [50, 0], c: [100, 0] });
  });

  it("should leave a group alone when one of its parts is not drawn", () => {
    const actions = [at("a", 60, 30)];
    const s = row();
    expect(Group.layOut({ current: s, actions, drawnOf: drawn({ c: null }) })).toBe(
      actions,
    );
  });

  it("should lay out again when a still move of the group asks for it", () => {
    const wide = drawn({ a: { size: { width: 90, height: 40 } } });
    expect(run(row(), [at("g", 0, 0)], { drawnOf: wide })).toEqual({
      g: [0, 0],
      a: [0, 0],
      b: [100, 0],
      c: [150, 0],
    });
  });

  it("should count what a part draws above and below its body", () => {
    const s = doc(
      group("g", 0, 0, { layout: COLUMN }),
      part("a", 0, 0, { parent: "g" }),
      part("b", 0, 50, { parent: "g" }),
    );
    const drawnOf = drawn({ a: { above: 20, below: 4 } });
    expect(run(s, [at("g", 0, 0)], { drawnOf })).toEqual({
      g: [0, 0],
      a: [0, 20],
      b: [0, 20 + 40 + 4 + 10],
    });
  });

  it("should leave room for the control icon of a part that sends commands", () => {
    const config = { variant: "setpoint", commandChannel: 1 } as const;
    const s = doc(
      group("g", 0, 0, { layout: COLUMN }),
      part("a", 0, 0, { parent: "g", config }),
      part("b", 0, 50, { parent: "g" }),
    );
    expect(run(s, [at("g", 0, 0)])).toMatchObject({ b: [0, 40 + 24 + 10] });
  });

  it("should line up the bodies of a row under the name of one of them", () => {
    const drawnOf = drawn({ b: { above: 18 } });
    expect(run(row(), [at("g", 0, 0)], { drawnOf })).toMatchObject({
      g: [0, 0],
      a: [0, 18],
      b: [50, 18],
      c: [100, 18],
    });
  });

  it("should keep the wide names of a row apart", () => {
    const wide = { left: 20, right: 20 };
    const drawnOf = drawn({ a: wide, b: wide });
    expect(run(row(), [at("g", 0, 0)], { drawnOf })).toMatchObject({
      g: [0, 0],
      a: [20, 0],
      b: [110, 0],
      c: [180, 0],
    });
  });

  it("should lay out the innermost group first", () => {
    const s = doc(
      group("outer", 0, 0, { layout: ROW }),
      group("inner", 0, 0, { layout: COLUMN }, "outer"),
      part("a", 0, 0, { parent: "inner" }),
      part("b", 0, 50, { parent: "inner" }),
      part("c", 50, 0, { parent: "outer" }),
      part("m", 2, 30),
    );
    const drawnOf = drawn({ m: { size: { width: 80, height: 40 } } });
    expect(run(s, [join("m", "inner")], { drawnOf })).toMatchObject({
      inner: [0, 0],
      a: [0, 0],
      m: [0, 50],
      b: [0, 100],
      c: [90, 0],
    });
  });

  it("should move a group inside a row with all it holds", () => {
    const s = doc(
      group("outer", 0, 0, { layout: ROW }),
      part("c", 0, 0, { parent: "outer" }),
      group("inner", 50, 0, {}, "outer"),
      part("a", 50, 0, { parent: "inner" }),
      part("b", 120, 70, { parent: "inner" }),
    );
    const drawnOf = drawn({ c: { size: { width: 100, height: 40 } } });
    expect(run(s, [at("outer", 0, 0)], { drawnOf })).toMatchObject({
      inner: [110, 0],
      a: [110, 0],
      b: [180, 70],
    });
  });

  it("should make room for a free group whose part moved", () => {
    const s = doc(
      group("outer", 0, 0, { layout: ROW }),
      group("inner", 0, 0, {}, "outer"),
      part("a", 0, 0, { parent: "inner" }),
      part("b", 0, 70, { parent: "inner" }),
      part("c", 50, 0, { parent: "outer" }),
    );
    expect(run(s, [at("b", 60, 70)], { held: true })).toMatchObject({
      inner: [0, 0],
      b: [60, 70],
      c: [110, 0],
    });
    expect(run(s, [at("a", 20, 0), at("b", 20, 70)])).toMatchObject({
      outer: [0, 0],
      inner: [0, 0],
      a: [0, 0],
      b: [0, 70],
    });
  });

  it("should leave room for the padding of a free group inside a row", () => {
    const padding = Node.GroupBox.evenly(10);
    const s = doc(
      group("outer", 0, 0, { layout: ROW }),
      group("inner", 0, 0, { padding }, "outer"),
      part("a", 10, 10, { parent: "inner" }),
      part("c", 50, 0, { parent: "outer" }),
    );
    expect(run(s, [at("outer", 0, 0)])).toMatchObject({
      inner: [0, 0],
      a: [10, 10],
      c: [70, 10],
    });
  });

  describe("a group inside a row", () => {
    const named = drawn({ a: { above: 18 } });
    const nested = (fields: Parameters<typeof createConfig>[0], name?: string) =>
      doc(
        group("outer", 0, 0, { layout: ROW }),
        part("c", 0, 0, { parent: "outer" }),
        { ...group("inner", 50, 0, { layout: COLUMN, ...fields }, "outer"), name },
        part("a", 50, 18, { parent: "inner" }),
        part("b", 50, 68, { parent: "inner" }),
      );

    it("should line up by its parts when it draws nothing of its own", () => {
      expect(run(nested({}), [at("outer", 0, 0)], { drawnOf: named })).toEqual({
        outer: [0, 0],
        c: [0, 18],
        inner: [50, 0],
        a: [50, 18],
        b: [50, 68],
      });
    });

    it("should line up by the parts of a group inside it that draws nothing", () => {
      const s = doc(
        group("outer", 0, 0, { layout: ROW }),
        part("c", 0, 0, { parent: "outer" }),
        group("middle", 50, 0, { layout: COLUMN }, "outer"),
        group("inner", 50, 0, { layout: COLUMN }, "middle"),
        part("a", 50, 18, { parent: "inner" }),
      );
      expect(run(s, [at("outer", 0, 0)], { drawnOf: named })).toMatchObject({
        c: [0, 18],
        a: [50, 18],
      });
    });

    it("should not line up by a tee in it", () => {
      const s = doc(
        group("outer", 0, 0, { layout: ROW }),
        part("c", 0, 0, { parent: "outer" }),
        group("inner", 50, 0, {}, "outer"),
        part("tee", 50, 0, { parent: "inner", config: TEE }),
        part("a", 50, 60, { parent: "inner" }),
      );
      expect(run(s, [at("outer", 0, 0)])).toMatchObject({ c: [0, 60], a: [50, 60] });
    });

    it.each([
      ["b", 70, 50],
      ["b", 30, 62],
      ["a", 50, 32],
    ])("should hold still while a person drags %s in it to (%d, %d)", (key, x, y) => {
      const s = doc(
        group("outer", 0, 0, { layout: ROW }),
        part("c", 0, 18, { parent: "outer" }),
        group("inner", 50, 0, { layout: COLUMN }, "outer"),
        part("a", 50, 18, { parent: "inner" }),
        part("b", 50, 68, { parent: "inner" }),
        part("d", 100, 18, { parent: "outer" }),
      );
      expect(run(s, [at(key, x, y)], { drawnOf: named, held: true })).toMatchObject({
        c: [0, 18],
        d: [100, 18],
        [key]: [x, y],
      });
    });

    it.each([
      ["a fill", nested({ fillColor: RED, padding: Node.GroupBox.evenly(0) })],
      ["a border", nested({ strokeColor: RED, padding: Node.GroupBox.evenly(0) })],
    ])("should line up by its frame when it has %s", (_, s) => {
      expect(run(s, [at("outer", 0, 0)], { drawnOf: named })).toMatchObject({
        c: [0, 0],
        a: [50, 18],
      });
    });

    it("should line up by its frame when it has a label", () => {
      const drawnOf = drawn({
        a: { above: 18 },
        inner: { label: { width: 30, height: 20 } },
      });
      expect(run(nested({}, "Pumps"), [at("outer", 0, 0)], { drawnOf })).toMatchObject({
        c: [0, 0],
        a: [50, 18 + 26],
      });
    });
  });

  it("should not reach past a container", () => {
    const wall = schematic.wallZ.parse({
      kind: "scope",
      outline: { type: "builtin", name: "rectangle" },
      dimensions: { width: 200, height: 100 },
    });
    const s = doc(
      group("outer", 0, 0, { layout: ROW }),
      group("box", 0, 0, { wall }, "outer"),
      part("a", 30, 30, { parent: "box" }),
      part("c", 210, 0, { parent: "outer" }),
    );
    const actions = [at("a", 60, 60)];
    expect(Group.layOut({ current: s, actions, drawnOf: drawn() })).toBe(actions);
  });

  it("should not place the tees of the lines in a group", () => {
    const s = row(part("tee", 70, 90, { parent: "g", config: TEE }));
    expect(run(s, [at("a", 60, 30)])).toMatchObject({ tee: [70, 90], a: [50, 0] });
  });

  describe("a change of the layout", () => {
    const setLayout = (layout: schematic.GroupLayout): schematic.Action =>
      schematic.set({ path: ["nodes", "g", "config", "layout"], value: layout });

    it("should read loose parts line by line, and keep their corner", () => {
      const s = doc(
        group("g", 100, 100),
        part("d", 190, 185, { parent: "g" }),
        part("c", 100, 180, { parent: "g" }),
        part("b", 180, 104, { parent: "g" }),
        part("a", 100, 100, { parent: "g" }),
      );
      expect(run(s, [setLayout(ROW)])).toEqual({
        g: [100, 100],
        a: [100, 100],
        b: [150, 100],
        c: [200, 100],
        d: [250, 100],
      });
    });

    it("should keep the order of the layout before", () => {
      expect(run(row(), [setLayout(COLUMN)])).toEqual({
        g: [0, 0],
        a: [0, 0],
        b: [0, 50],
        c: [0, 100],
      });
      const grid = schematic.groupLayoutZ.parse({ type: "grid", gap: 10 });
      expect(run(row(), [setLayout(grid)])).toMatchObject({ b: [50, 0], c: [0, 50] });
    });

    it("should spread the parts by a new gap", () => {
      const path = ["nodes", "g", "config", "layout", "gap"];
      expect(run(row(), [schematic.set({ path, value: 30 })])).toEqual({
        g: [0, 0],
        a: [0, 0],
        b: [70, 0],
        c: [140, 0],
      });
    });

    it("should move the edge and not the parts when the padding changes", () => {
      const path = ["nodes", "g", "config", "padding"];
      const value = { top: 5, right: 6, bottom: 7, left: 8 };
      expect(run(row(), [schematic.set({ path, value })])).toEqual({
        g: [-8, -5],
        a: [0, 0],
        b: [50, 0],
        c: [100, 0],
      });
    });

    it("should move the edge when a fill brings padding with it", () => {
      const path = ["nodes", "g", "config", "fillColor"];
      expect(run(row(), [schematic.set({ path, value: RED })])).toMatchObject({
        g: [-16, -16],
        a: [0, 0],
      });
    });
  });

  it("should lay out a new group that brings a layout and its parts", () => {
    const s = doc(part("a", 0, 0), part("b", 90, 4));
    const [node] = doc(group("g", 0, 0, { layout: ROW })).nodes;
    expect(
      run(s, [schematic.setNode({ node }), join("a", "g"), join("b", "g")]),
    ).toEqual({ g: [0, 0], a: [0, 0], b: [50, 0] });
  });
});
