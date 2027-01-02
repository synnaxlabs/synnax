// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { DataType, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  type Contents,
  createChoices,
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

const createChannel = (
  key: number,
  name: string,
  parent: { group?: string; project?: string } = {},
): Contents["channels"][number] =>
  new channel.Channel({ key, name, dataType: DataType.FLOAT32, ...parent });

/** A Core with the project "Test", a folder "Pumps" in it, and some channels there. */
const createContents = (...names: string[]): Contents => {
  const project = uuid.create();
  const group = uuid.create();
  return {
    projects: [{ key: project, name: "Test" }],
    folders: [{ key: group, name: "Pumps", parent: { type: "project", key: project } }],
    channels: names.map((name, i) => createChannel(i + 1, name, { group })),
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
        createChannel(8, "state", { project: projects[0].key }),
        createChannel(9, "clock"),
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
      channels: [createChannel(1, "speed", { group: inner })],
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
    const channel = { projects: [], folders: [], channels: [createChannel(1, "x")] };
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

describe("createChoices", () => {
  it("should keep two channels apart that have one key on two Cores", () => {
    const a = createTree(createContents("flow"));
    const b = createTree(createContents("torque"));
    const lines = mergeTrees(
      new Map([
        ["a", a],
        ["b", b],
      ]),
    );
    const { root, numbers } = createChoices(lines);
    expect(new Set(numbers.values()).size).toBe(2);
    const [pumps] = root.branches[0].branches;
    expect(pumps.leaves.map(({ path }) => path)).toEqual([
      "Test.Pumps.flow",
      "Test.Pumps.torque",
    ]);
    expect(pumps.leaves.map(({ channel: { key } }) => key)).toEqual([
      ...numbers.values(),
    ]);
  });

  it("should leave out a folder with no channel", () => {
    const lines = mergeTrees(new Map([["a", createTree(createContents())]]));
    expect(createChoices(lines).root.branches).toEqual([]);
  });
});
