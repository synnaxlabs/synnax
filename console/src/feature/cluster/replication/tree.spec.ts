// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  type Contents,
  createTree,
  type Item,
  mergeTrees,
  type Shared,
} from "@/feature/cluster/replication/tree";

/** Draws a tree as its names, with what is inside in brackets. */
const draw = (items: readonly (Item | Shared)[]): string =>
  items
    .map(({ name, items }) => (items.length > 0 ? `${name}(${draw(items)})` : name))
    .join(" ");

/** A Core with the project "Test", a folder "Pumps" in it, and some channels there. */
const createContents = (...names: string[]): Contents => {
  const project = uuid.create();
  const group = uuid.create();
  return {
    projects: [{ key: project, name: "Test" }],
    folders: [{ key: group, name: "Pumps", parent: { type: "project", key: project } }],
    channels: names.map((name, i) => ({ key: i + 1, name, group })),
  };
};

describe("createTree", () => {
  it("should put each channel in its folder, its project, or at the top", () => {
    const { projects, folders, channels } = createContents("speed");
    const tree = createTree({
      projects,
      folders,
      channels: [
        ...channels,
        { key: 8, name: "state", project: projects[0].key },
        { key: 9, name: "clock" },
      ],
    });
    expect(draw(tree)).toBe("clock Test(Pumps(speed) state)");
  });

  it("should find the folder of a folder that comes later in the list", () => {
    const [outer, inner] = [uuid.create(), uuid.create()];
    const tree = createTree({
      projects: [],
      folders: [
        { key: inner, name: "Inner", parent: { type: "group", key: outer } },
        { key: outer, name: "Outer" },
      ],
      channels: [{ key: 1, name: "speed", group: inner }],
    });
    expect(draw(tree)).toBe("Outer(Inner(speed))");
  });

  it("should keep a folder with no channel, as a policy can name it", () => {
    expect(draw(createTree(createContents()))).toBe("Test(Pumps)");
  });
});

describe("mergeTrees", () => {
  it("should show what two Cores have at one path as one line", () => {
    const a = createTree(createContents("flow", "speed"));
    const b = createTree(createContents("speed", "torque"));
    const merged = mergeTrees(
      new Map([
        ["a", a],
        ["b", b],
      ]),
    );
    expect(draw(merged)).toBe("Test(Pumps(flow speed torque))");
    const [flow, speed] = merged[0].items[0].items;
    expect([...flow.on.keys()]).toEqual(["a"]);
    expect(speed.on.get("a")?.id).toEqual({ type: "channel", key: "2" });
    expect(speed.on.get("b")?.id).toEqual({ type: "channel", key: "1" });
  });

  it("should keep a folder and a channel of one name apart", () => {
    const folder = { projects: [], channels: [], folders: [{ key: "f", name: "x" }] };
    const channel = { projects: [], folders: [], channels: [{ key: 1, name: "x" }] };
    const merged = mergeTrees(
      new Map([
        ["a", createTree(folder)],
        ["b", createTree(channel)],
      ]),
    );
    expect(merged.map(({ type }) => type).toSorted()).toEqual(["channel", "group"]);
  });

  it("should keep two projects of one Core with one name apart", () => {
    const projects = [
      { key: uuid.create(), name: "Test" },
      { key: uuid.create(), name: "Test" },
    ];
    const tree = createTree({ projects, folders: [], channels: [] });
    expect(mergeTrees(new Map([["a", tree]]))).toHaveLength(2);
  });
});
