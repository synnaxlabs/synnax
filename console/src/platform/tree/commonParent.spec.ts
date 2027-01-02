// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Tree } from "@/platform/tree";

// root > {a > {b > c}, d}
const parents: Record<string, string> = { a: "root", b: "a", c: "b", d: "root" };
const getParent = (key: string): string | undefined => parents[key];

describe("Tree.getCommonParent", () => {
  it("should return the parent of siblings", () => {
    expect(Tree.getCommonParent({ getParent }, ["a", "d"])).toBe("root");
  });

  it("should return the nearest node above items at different depths", () => {
    expect(Tree.getCommonParent({ getParent }, ["c", "b"])).toBe("a");
    expect(Tree.getCommonParent({ getParent }, ["c", "d"])).toBe("root");
  });

  it("should return the parent of one item", () => {
    expect(Tree.getCommonParent({ getParent }, ["c"])).toBe("b");
  });

  it("should return undefined when an item does not show", () => {
    expect(Tree.getCommonParent({ getParent }, ["c", "missing"])).toBeUndefined();
    expect(Tree.getCommonParent({ getParent }, [])).toBeUndefined();
  });
});
