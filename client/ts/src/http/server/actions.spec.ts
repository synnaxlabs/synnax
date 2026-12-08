// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { http } from "@/http";

describe("actionZ", () => {
  it("should parse a set action that the set builder makes", () => {
    const action = http.server.set({ path: ["name"], value: "Other API" });
    expect(http.server.actionZ.parse(action)).toEqual(action);
  });

  it("should parse a remove action that the remove builder makes", () => {
    const action = http.server.remove({ path: [], key: "port" });
    expect(http.server.actionZ.parse(action)).toEqual(action);
  });

  it("should reject an action of an unknown type", () => {
    expect(http.server.actionZ.safeParse({ type: "rename" }).success).toBe(false);
  });
});
