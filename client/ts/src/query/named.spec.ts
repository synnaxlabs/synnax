// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { query } from "@/query";

const named = (key: string) => ({ type: "named", key });

describe("mapNamed", () => {
  it("should replace each named reference, at any depth", () => {
    const value = { title: { style: named("a") }, axes: [{ style: named("b") }] };
    expect(query.mapNamed(value, ({ key }) => ({ type: "fixed", key }))).toEqual({
      title: { style: { type: "fixed", key: "a" } },
      axes: [{ style: { type: "fixed", key: "b" } }],
    });
    expect(value.title.style).toEqual(named("a"));
  });

  it("should take out a reference that the map returns undefined for", () => {
    const value = { color: named("a"), style: named("b") };
    const mapped = query.mapNamed(value, (ref) => (ref.key === "a" ? undefined : ref));
    expect(mapped.color).toBeUndefined();
    expect(mapped.style).toBe(value.style);
  });

  it("should return the value itself when the map leaves every reference", () => {
    const value = [{ style: named("a"), at: TimeSpan.seconds(1), n: null }];
    expect(query.mapNamed(value, (ref) => ref)).toBe(value);
  });

  it("should leave an object that only looks like a reference", () => {
    const value = [{ type: "fixed", key: "a" }, { type: "named" }, "named"];
    expect(query.mapNamed(value, () => null)).toBe(value);
  });
});
