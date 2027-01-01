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
import { describeCompareCursors } from "@/testutil";

const KEY = "22222222-2222-4222-8222-222222222222";

describe("whereZ", () => {
  it("should parse nested and, or, and not children", () => {
    const where = modbus.server.whereZ.parse({
      and: [{ name: { contains: "PLC" } }],
      or: [{ rack: { eq: 1 } }],
      not: { key: { in: [KEY] } },
    });
    expect(where.and?.[0]?.name).toEqual({ contains: "PLC" });
    expect(where.not?.key).toEqual({ in: [KEY] });
  });

  it("should parse a null child list as absent", () => {
    expect(modbus.server.whereZ.parse({ and: null }).and).toBeUndefined();
  });

  it("should reject a field the filter does not have", () => {
    expect(modbus.server.whereZ.safeParse({ reads: { eq: [] } }).success).toBe(false);
  });
});

describe("retrieveRequestZ", () => {
  it("should parse an empty request", () => {
    expect(modbus.server.retrieveRequestZ.parse({})).toEqual({});
  });

  it("should parse a where, a cursor, and a limit", () => {
    const req = modbus.server.retrieveRequestZ.parse({
      where: { name: { eq: "PLC" } },
      after: { key: KEY },
      limit: 10,
    });
    expect(req.where?.name).toEqual({ eq: "PLC" });
    expect(req.limit).toBe(10);
  });

  it("should reject a field the request does not have", () => {
    expect(modbus.server.retrieveRequestZ.safeParse({ reads: [] }).success).toBe(false);
  });
});

const record = (key: string, name: string): modbus.server.Server =>
  modbus.server.serverZ.parse({
    key,
    rack: 1,
    name,
    connection: { transport: "tcp", address: { host: "plc" } },
  });

describeCompareCursors(modbus.server, record);
