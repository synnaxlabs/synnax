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

import { Select } from "@/schematic/select";

const createNode = (key: string, name = "valve"): schematic.Node =>
  schematic.nodeZ.parse({
    key,
    position: { x: 0, y: 0 },
    config: { variant: "symbol", spec: { type: "builtin", name } },
  });

const createPipe = (
  key: string,
  from: string,
  to: string,
  variant = "pipe",
): schematic.Edge =>
  schematic.edgeZ.parse({
    key,
    source: { node: from, param: "1" },
    target: { node: to, param: "2" },
    config: { variant },
  });

// a -p1- j -p2- b -p4- c, and j -p3- d. j is a junction; a, b, c, and d are valves.
const NODES = [
  createNode("a"),
  createNode("j", "cross_junction"),
  createNode("b"),
  createNode("c"),
  createNode("d"),
];
const EDGES = [
  createPipe("p1", "a", "j"),
  createPipe("p2", "j", "b"),
  createPipe("p3", "j", "d"),
  createPipe("p4", "b", "c"),
];
const ALL = ["a", "b", "c", "d", "j", "p1", "p2", "p3", "p4"];
const NONE: ReadonlySet<string> = new Set();

describe("Select.connected", () => {
  const grow = (selected: string[], pinned = NONE): string[] =>
    Select.connected({ nodes: NODES, edges: EDGES, selected, pinned }).sort();

  it("should select the line through a junction and stop at a valve", () => {
    expect(grow(["p1"])).toEqual(["p1", "p2", "p3"]);
  });

  it("should select the system once the line is selected", () => {
    expect(grow(["p1", "p2", "p3"])).toEqual(ALL);
  });

  it("should select the lines at a selected valve first", () => {
    expect(grow(["b"])).toEqual(["b", "p1", "p2", "p3", "p4"]);
  });

  it("should add nothing when the system is selected", () => {
    expect(grow(ALL)).toEqual(ALL);
  });

  it("should keep the selected keys first", () => {
    expect(
      Select.connected({
        nodes: NODES,
        edges: EDGES,
        selected: ["p2"],
        pinned: NONE,
      }).slice(0, 1),
    ).toEqual(["p2"]);
  });

  it("should neither add nor pass through a pinned item", () => {
    expect(grow(["p1"], new Set(["p3"]))).toEqual(["p1", "p2"]);
    expect(grow(["p1", "p2", "p3"], new Set(["b"]))).toEqual([
      "a",
      "d",
      "j",
      "p1",
      "p2",
      "p3",
    ]);
  });
});

describe("Select.sameKind", () => {
  const nodes = [
    ...NODES,
    createNode("ball", "ball_valve"),
    schematic.nodeZ.parse({
      key: "box",
      position: { x: 0, y: 0 },
      config: { variant: "group_box" },
    }),
  ];
  const edges = [...EDGES, createPipe("air", "c", "ball", "pneumatic")];
  const same = (selected: string[], pinned = NONE): string[] =>
    Select.sameKind({ nodes, edges, selected, pinned }).sort();

  it("should select each symbol that draws the same symbol", () => {
    expect(same(["a"])).toEqual(["a", "b", "c", "d"]);
  });

  it("should select each pipe of the same variant", () => {
    expect(same(["p1"])).toEqual(["p1", "p2", "p3", "p4"]);
    expect(same(["air"])).toEqual(["air"]);
  });

  it("should select each kind in a mixed selection", () => {
    expect(same(["ball", "air"])).toEqual(["air", "ball"]);
    expect(same(["j", "air"])).toEqual(["air", "j"]);
  });

  it("should never add a group box", () => {
    expect(same(["box", "ball"])).toEqual(["ball", "box"]);
  });

  it("should never add a pinned item", () => {
    expect(same(["a"], new Set(["c"]))).toEqual(["a", "b", "d"]);
    expect(same(["p1"], new Set(["p4"]))).toEqual(["p1", "p2", "p3"]);
  });

  it("should take an old name as the kind of the built-in it draws the same as", () => {
    // valve is the old name of gate_valve, which a channel drop or the toolbar adds.
    const mixed = [createNode("old", "valve"), createNode("new", "gate_valve")];
    expect(
      Select.sameKind({ nodes: mixed, edges: [], selected: ["new"], pinned: NONE }),
    ).toEqual(["new", "old"]);
  });
});
