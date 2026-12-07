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

describe("propertiesZ", () => {
  it("should parse legacy properties with the line flat beside the port", () => {
    const properties = {
      port: "/dev/ttyUSB0",
      baudRate: 115200,
      dataBits: 7,
      parity: "even",
      stopBits: "2",
      flowControl: "hardware",
      read: { "entry#message": { index: 1, channels: { "/temp": 2 } } },
      write: { "target#field": 3 },
    };
    expect(serial.propertiesZ.parse(properties)).toEqual(properties);
  });

  it("should apply the line defaults to absent fields", () => {
    expect(serial.propertiesZ.parse({ port: "COM3", parity: "odd" })).toEqual({
      port: "COM3",
      baudRate: 9600,
      dataBits: 8,
      parity: "odd",
      stopBits: "1",
      flowControl: "none",
      read: {},
      write: {},
    });
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty port", { port: "" }],
    ["four data bits", { port: "COM3", dataBits: 4 }],
    ["an unknown parity", { port: "COM3", parity: "third" }],
  ];
  it.each(INVALID)("should reject %s", (_, properties) => {
    expect(serial.propertiesZ.safeParse(properties).success).toBe(false);
  });
});
