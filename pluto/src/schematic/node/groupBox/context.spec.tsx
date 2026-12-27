// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { GroupBox } from "@/schematic/node/groupBox";

const PARENTS = new Map([
  ["middle", "outer"],
  ["valve", "outer"],
  ["inner", "middle"],
]);

const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
  <GroupBox.Parents.Context value={PARENTS}>{children}</GroupBox.Parents.Context>
);

describe("GroupBox.useDepth", () => {
  it.each([
    ["outer", 0],
    ["middle", 1],
    ["valve", 1],
    ["inner", 2],
    ["alone", 0],
  ])("should count the group boxes that hold %s", (key, depth) => {
    const { result } = renderHook(() => GroupBox.useDepth(key), { wrapper: Wrapper });
    expect(result.current).toBe(depth);
  });
});

describe("GroupBox.useMembers", () => {
  it.each([
    ["outer", ["middle", "valve"]],
    ["middle", ["inner"]],
    ["alone", []],
  ])("should give the nodes that %s holds itself", (key, members) => {
    const { result } = renderHook(() => GroupBox.useMembers(key), { wrapper: Wrapper });
    expect(result.current).toEqual(members);
  });
});

describe("GroupBox.ancestorsOf", () => {
  it("should give the group boxes that hold a key, innermost first", () => {
    expect(GroupBox.ancestorsOf("inner", PARENTS)).toEqual(["middle", "outer"]);
    expect(GroupBox.ancestorsOf("outer", PARENTS)).toEqual([]);
  });

  it("should end when two group boxes hold each other", () => {
    const parents = new Map([
      ["a", "b"],
      ["b", "a"],
    ]);
    expect(GroupBox.ancestorsOf("a", parents)).toContain("b");
  });
});
