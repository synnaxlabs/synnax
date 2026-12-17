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
