// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { CSS } from "@/css";

describe("cls", () => {
  it("should join strings with spaces", () => {
    expect(CSS.cls("a", "b", "c")).toBe("a b c");
  });

  it("should drop falsy values", () => {
    expect(CSS.cls("a", false, null, undefined, "", 0, NaN, 0n, true, "b")).toBe("a b");
  });

  it("should keep non-zero numbers", () => {
    expect(CSS.cls(1, 2n)).toBe("1 2");
  });

  it("should flatten nested arrays", () => {
    expect(CSS.cls(["a", ["b", false, ["c"]]], "d")).toBe("a b c d");
  });

  it("should add the keys of an object whose values are truthy", () => {
    expect(CSS.cls({ a: true, b: false, c: 1, d: null }, "e")).toBe("a c e");
  });

  it("should return an empty string with no classes", () => {
    expect(CSS.cls()).toBe("");
  });
});
