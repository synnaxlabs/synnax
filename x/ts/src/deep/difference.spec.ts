// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { deep } from "@/deep";

describe("deep/difference", () => {
  it("should return a map of differences between two objects", () => {
    const obj1 = {
      a: 1,
      b: 2,
      c: {
        d: 4,
        e: 5,
        f: [6, 7, 8],
      },
    };
    const obj2 = {
      a: 1,
      b: 3,
      c: {
        d: 4,
        e: 6,
        f: [6, 7, 8],
      },
    };
    const diff = deep.difference(obj1, obj2);
    expect(Object.keys(diff).length).toEqual(2);
    expect(diff.b).toEqual([2, 3]);
    expect(diff["c.e"]).toEqual([5, 6]);
  });

  it("should not report two null values as a difference", () => {
    expect(deep.difference({ a: null }, { a: null })).toEqual({});
  });

  it("should report a null value against an object", () => {
    expect(deep.difference({ a: null }, { a: {} })).toEqual({ a: [null, {}] });
  });
  it("should report two dates with different times", () => {
    const a = new Date(1);
    const b = new Date(2);
    expect(deep.difference({ t: a }, { t: b })).toEqual({ t: [a, b] });
  });

  it("should not report two dates with the same time", () => {
    expect(deep.difference({ t: new Date(1) }, { t: new Date(1) })).toEqual({});
  });

  it("should report an array against an object", () => {
    expect(deep.difference({ a: [] }, { a: {} })).toEqual({ a: [[], {}] });
  });
});
