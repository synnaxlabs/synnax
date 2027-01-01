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

import { GroupBox } from "@/schematic/node/groupBox";

const wall = {
  kind: "scope",
  outline: { type: "builtin", name: "rectangle" },
  dimensions: { width: 200, height: 100 },
} as const;
const group = GroupBox.createConfig();

describe("GroupBox.isContainer", () => {
  it("should hold only for a group box with a wall", () => {
    expect(GroupBox.isContainer({ ...group, wall })).toBe(true);
    expect(GroupBox.isContainer(group)).toBe(false);
    expect(GroupBox.isContainer(undefined)).toBe(false);
  });
});

describe("GroupBox.isAssembly", () => {
  it("should hold only for a group box that is an assembly", () => {
    expect(GroupBox.isAssembly({ ...group, assembly: true })).toBe(true);
    expect(GroupBox.isAssembly(group)).toBe(false);
    expect(GroupBox.isAssembly(undefined)).toBe(false);
  });
});

describe("GroupBox.isPlain", () => {
  it("should hold for a group that is neither a container nor an assembly", () => {
    expect(GroupBox.isPlain(group)).toBe(true);
    expect(GroupBox.isPlain({ ...group, wall })).toBe(false);
    expect(GroupBox.isPlain({ ...group, assembly: true })).toBe(false);
    expect(GroupBox.isPlain(undefined)).toBe(false);
  });
});

describe("GroupBox.isLaidOut", () => {
  const layout = schematic.groupLayoutZ.parse({ type: "row" });

  it("should hold for a group with a layout", () => {
    expect(GroupBox.isLaidOut({ ...group, layout })).toBe(true);
    expect(GroupBox.isLaidOut(group)).toBe(false);
    expect(GroupBox.isLaidOut(undefined)).toBe(false);
  });

  it("should not hold for a container or an assembly", () => {
    expect(GroupBox.isLaidOut({ ...group, layout, wall })).toBe(false);
    expect(GroupBox.isLaidOut({ ...group, layout, assembly: true })).toBe(false);
  });
});
