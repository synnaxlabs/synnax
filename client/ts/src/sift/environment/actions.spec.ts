// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { sift } from "@/sift";
import { reduceAll } from "@/sift/environment/actions";

const API_KEY = "33333333-3333-4333-8333-333333333333";

const createEnvironment = (): sift.environment.Environment =>
  sift.environment.environmentZ.parse({
    key: "22222222-2222-4222-8222-222222222222",
    rack: 1,
    name: "Production",
    address: { host: "api.siftstack.com" },
  });

describe("actionZ", () => {
  it("should parse a set action that the set builder makes", () => {
    const action = sift.environment.set({ path: ["name"], value: "Staging" });
    expect(sift.environment.actionZ.parse(action)).toEqual(action);
  });

  it("should parse a remove action that the remove builder makes", () => {
    const action = sift.environment.remove({ path: ["address"], key: "port" });
    expect(sift.environment.actionZ.parse(action)).toEqual(action);
  });

  it("should reject an action of an unknown type", () => {
    expect(sift.environment.actionZ.safeParse({ type: "rename" }).success).toBe(false);
  });
});

describe("reduceAll", () => {
  it("should set the API key of an environment that has none", () => {
    const { next } = reduceAll(createEnvironment(), [
      sift.environment.set({ path: ["api_key"], value: API_KEY }),
    ]);
    expect(next.apiKey).toBe(API_KEY);
  });

  it("should clear the API key with a null set", () => {
    const keyed = { ...createEnvironment(), apiKey: API_KEY };
    const { next } = reduceAll(keyed, [
      sift.environment.set({ path: ["api_key"], value: null }),
    ]);
    expect(next.apiKey).toBeUndefined();
  });
});
