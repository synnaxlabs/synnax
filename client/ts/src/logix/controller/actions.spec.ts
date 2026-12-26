// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { logix } from "@/logix";

describe("actionZ", () => {
  it("should parse a set action that the set builder makes", () => {
    const action = logix.controller.set({ path: ["name"], value: "Other PLC" });
    expect(logix.controller.actionZ.parse(action)).toEqual(action);
  });

  it("should parse a set of the whole read list", () => {
    const action = logix.controller.set({ path: ["reads"], value: [] });
    expect(logix.controller.actionZ.parse(action)).toEqual(action);
  });

  it("should reject an action of an unknown type", () => {
    expect(logix.controller.actionZ.safeParse({ type: "rename" }).success).toBe(false);
  });
});

describe("dispatchReqZ", () => {
  it("should parse a request that holds several actions", () => {
    const req = logix.controller.dispatchReqZ.parse({
      key: "22222222-2222-4222-8222-222222222222",
      dispatchKey: "d1",
      actions: [
        logix.controller.set({ path: ["name"], value: "PLC" }),
        logix.controller.set({ path: ["writes"], value: [] }),
      ],
    });
    expect(req.actions.map(({ type }) => type)).toEqual(["set", "set"]);
  });
});
