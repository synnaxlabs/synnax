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
    expect(controller.reads).toEqual([]);
    expect(controller.writes).toEqual([]);
  });

  it("should parse the bindings", () => {
    const reads = [{ key: "4", tag: "Program:Main.Speed", channel: 4 }];
    const writes = [{ key: "7", tag: "Valves[2].Open", channel: 7 }];
    const controller = logix.controller.controllerZ.parse({
      ...CONTROLLER,
      reads,
      writes,
    });
    expect(controller.reads).toEqual(reads);
    expect(controller.writes).toEqual(writes);
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty name", { name: "" }],
    ["an empty host", { address: { host: "" } }],
    ["port 0", { address: { host: "plc", port: 0 } }],
    ["a path of one number", { path: "1" }],
    ["a path with a space", { path: "1, 0" }],
    ["a read with no tag", { reads: [{ key: "2", tag: "", channel: 2 }] }],
    ["a write with no channel", { writes: [{ key: "0", tag: "Speed", channel: 0 }] }],
    [
      "two writes on one channel",
      {
        writes: [
          { key: "2", tag: "Start", channel: 2 },
          { key: "3", tag: "Stop", channel: 2 },
        ],
      },
    ],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(
      logix.controller.controllerZ.safeParse({ ...CONTROLLER, ...change }).success,
    ).toBe(false);
  });
});
