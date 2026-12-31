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
import { TimeStamp } from "@/telem";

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

  it("should report two maps with different entries at the map's path", () => {
    const a = new Map([["k", 1]]);
    const b = new Map([["k", 2]]);
    expect(deep.difference({ m: a }, { m: b })).toEqual({ m: [a, b] });
  });

  it("should not report two maps with the same entries", () => {
    expect(
      deep.difference({ m: new Map([["k", 1]]) }, { m: new Map([["k", 1]]) }),
    ).toEqual({});
  });

  it("should report two sets with different members at the set's path", () => {
    const a = new Set([1]);
    const b = new Set([2]);
    expect(deep.difference({ s: a }, { s: b })).toEqual({ s: [a, b] });
  });

  it("should not report two sets with the same members", () => {
    expect(deep.difference({ s: new Set([1]) }, { s: new Set([1]) })).toEqual({});
  });

  it("should report two timestamps with different values at the instance's path", () => {
    const a = new TimeStamp(1);
    const b = new TimeStamp(2);
    const diff = deep.difference({ t: a }, { t: b });
    expect(Object.keys(diff)).toEqual(["t"]);
    expect(diff.t).toEqual([a, b]);
  });

  it("should not report two timestamps with the same value", () => {
    expect(deep.difference({ t: new TimeStamp(1) }, { t: new TimeStamp(1) })).toEqual(
      {},
    );
  });
});
