// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { modbus } from "@/modbus";

describe("actionZ", () => {
  it("should parse a set action that the set builder makes", () => {
    const action = modbus.server.set({ path: ["name"], value: "Other PLC" });
    expect(modbus.server.actionZ.parse(action)).toEqual(action);
  });

  it("should parse a remove action that the remove builder makes", () => {
    const action = modbus.server.remove({ path: ["reads"], key: "temp" });
    expect(modbus.server.actionZ.parse(action)).toEqual(action);
  });

  it("should parse a move action that the move builder makes", () => {
    const action = modbus.server.move({ path: ["writes"], key: "valve" });
    expect(modbus.server.actionZ.parse(action)).toEqual(action);
  });

  it("should reject an action of an unknown type", () => {
    expect(modbus.server.actionZ.safeParse({ type: "rename" }).success).toBe(false);
  });
});

describe("dispatchReqZ", () => {
  it("should parse a request that holds several actions", () => {
    const req = modbus.server.dispatchReqZ.parse({
      key: "22222222-2222-4222-8222-222222222222",
      dispatchKey: "d1",
      actions: [
        modbus.server.set({ path: ["name"], value: "PLC" }),
        modbus.server.remove({ path: ["reads"], key: "temp" }),
      ],
    });
    expect(req.actions.map(({ type }) => type)).toEqual(["set", "remove"]);
  });
});
