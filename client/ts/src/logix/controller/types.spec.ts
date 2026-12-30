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

const CONTROLLER = {
  key: "22222222-2222-4222-8222-222222222222",
  rack: 1,
  name: "PLC",
  address: { host: "plc" },
} as const;

describe("controllerZ", () => {
  it("should apply the defaults", () => {
    const controller = logix.controller.controllerZ.parse(CONTROLLER);
    expect(controller.path).toBe("1,0");
    expect(controller.address.port).toBeUndefined();
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty name", { name: "" }],
    ["an empty host", { address: { host: "" } }],
    ["port 0", { address: { host: "plc", port: 0 } }],
    ["a path of one number", { path: "1" }],
    ["a path with a space", { path: "1, 0" }],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(
      logix.controller.controllerZ.safeParse({ ...CONTROLLER, ...change }).success,
    ).toBe(false);
  });
});
