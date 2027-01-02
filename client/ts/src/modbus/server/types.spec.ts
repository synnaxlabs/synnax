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

const SERVER = {
  key: "22222222-2222-4222-8222-222222222222",
  rack: 1,
  name: "PLC",
  connection: { transport: "tcp", address: { host: "plc" } },
} as const;

describe("serverZ", () => {
  it("should parse a TCP server and apply the defaults", () => {
    const server = modbus.server.serverZ.parse(SERVER);
    expect(server.connection).toEqual({
      transport: "tcp",
      address: { host: "plc" },
      unitID: 255,
      bytesSwapped: false,
      wordsSwapped: false,
      timeout: 1000000000,
      retries: 1,
    });
    expect(server.requestPolicy).toEqual({
      maxReadRegisters: 125,
      maxWriteRegisters: 123,
      maxReadBits: 2000,
      maxWriteBits: 1968,
      maxGap: 125,
      writeFunction: "multiple",
      maskWriteSupported: false,
      delay: 0,
    });
  });

  it("should apply the defaults of an RTU connection", () => {
    const server = modbus.server.serverZ.parse({
      ...SERVER,
      connection: { transport: "rtu", serialPort: "COM3" },
    });
    expect(server.connection).toMatchObject({
      baudRate: 19200,
      parity: "even",
      stopBits: 1,
      unitID: 1,
    });
  });

  it("should parse the request counters of a status as numbers", () => {
    const details = modbus.server.statusDetailsZ.parse({
      rack: 1,
      server: SERVER.key,
      connected: true,
      stats: { requests: 7, retries: 1, lastResponse: 2000000 },
    });
    expect(details.stats?.requests).toEqual(7);
    expect(details.stats?.timeouts).toEqual(0);
    expect(details.stats?.lastResponse.milliseconds).toEqual(2);
  });

  const INVALID: [string, Record<string, unknown>][] = [
    [
      "a baud rate the Driver cannot set",
      { connection: { transport: "rtu", serialPort: "COM3", baudRate: 14400 } },
    ],
    ["an empty name", { name: "" }],
    ["no transport", { connection: { address: { host: "plc", port: 502 } } }],
    [
      "port 0",
      { connection: { ...SERVER.connection, address: { host: "plc", port: 0 } } },
    ],
    [
      "three stop bits",
      { connection: { transport: "rtu", serialPort: "COM3", stopBits: 3 } },
    ],
    ["an empty host", { connection: { ...SERVER.connection, address: { host: "" } } }],
    [
      "a timeout under a millisecond",
      { connection: { ...SERVER.connection, timeout: 1 } },
    ],
    [
      "an RTU unit of 248",
      { connection: { transport: "rtu", serialPort: "COM3", unitID: 248 } },
    ],
    ["an unknown write function", { requestPolicy: { writeFunction: "masked" } }],
    ["a read of 126 registers", { requestPolicy: { maxReadRegisters: 126 } }],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(modbus.server.serverZ.safeParse({ ...SERVER, ...change }).success).toBe(
      false,
    );
  });
});
