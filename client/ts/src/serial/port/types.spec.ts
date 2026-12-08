// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { serial } from "@/serial";

const PORT = {
  key: "22222222-2222-4222-8222-222222222222",
  rack: 1,
  name: "GPS receiver",
  path: "/dev/ttyUSB0",
  line: {},
} as const;

describe("portZ", () => {
  it("should parse a port and apply the line defaults", () => {
    expect(serial.port.portZ.parse(PORT).line).toEqual({
      baudRate: 9600,
      dataBits: 8,
      parity: "none",
      stopBits: "1",
      flowControl: "none",
    });
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty name", { name: "" }],
    ["an empty path", { path: "" }],
    ["four data bits", { line: { dataBits: 4 } }],
    ["an unknown parity", { line: { parity: "third" } }],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(serial.port.portZ.safeParse({ ...PORT, ...change }).success).toBe(false);
  });
});

describe("actionZ", () => {
  it("should parse a set on the baud rate of a port", () => {
    const action = serial.port.actionZ.parse({
      type: "set",
      set: { path: ["line", "baud_rate"], value: 115200 },
    });
    expect(action).toMatchObject({
      type: "set",
      set: { path: ["line", "baud_rate"], value: 115200 },
    });
  });
});

describe("resourceID", () => {
  it("should name the serial port type", () => {
    expect(serial.port.resourceID(PORT.key)).toEqual({
      type: "serial_port",
      key: PORT.key,
    });
  });
});
