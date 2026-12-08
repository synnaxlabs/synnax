// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { modbus } from "@/modbus";

const KEY = "22222222-2222-4222-8222-222222222222";

describe("whereZ", () => {
  it("should parse nested and, or, and not children", () => {
    const where = modbus.server.whereZ.parse({
      and: [{ name: { contains: "PLC" } }],
      or: [{ rack: { eq: 1 } }],
      not: { key: { in: [KEY] } },
    });
    expect(where.and?.[0].name).toEqual({ contains: "PLC" });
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

describe("compareCursors", () => {
  const [low, high] = [uuid.create(), uuid.create()].sort(compare.uuids);
  const record = (key: string, name: string): modbus.server.Server =>
    modbus.server.serverZ.parse({
      key,
      rack: 1,
      name,
      connection: { transport: "tcp", address: { host: "plc" } },
    });

  it("should order names by lower case, then by key", () => {
    const order: modbus.server.Order = { field: "name", descending: false };
    const positions = [
      record(high, "alpha"),
      record(low, "Beta"),
      record(low, "ALPHA"),
    ].map((r) => modbus.server.cursor(r, order));
    positions.sort((a, b) => modbus.server.compareCursors(a, b, order));
    expect(positions).toEqual([
      { key: low, name: "ALPHA" },
      { key: high, name: "alpha" },
      { key: low, name: "Beta" },
    ]);
  });

  it("should reverse the order and the key tie when descending", () => {
    const order: modbus.server.Order = { field: "name", descending: true };
    const early = modbus.server.cursor(record(low, "a"), order);
    const tie = modbus.server.cursor(record(high, "a"), order);
    const late = modbus.server.cursor(record(low, "b"), order);
    expect(
      [early, late, tie].sort((a, b) => modbus.server.compareCursors(a, b, order)),
    ).toEqual([late, tie, early]);
  });

  it("should return 0 for the same position", () => {
    const order: modbus.server.Order = { field: "name", descending: false };
    const a = modbus.server.cursor(record(low, "a"), order);
    expect(modbus.server.compareCursors(a, { ...a }, order)).toBe(0);
  });

  it("should order by key alone with no order", () => {
    const positions = [record(high, "a"), record(low, "b")].map((r) =>
      modbus.server.cursor(r),
    );
    expect(positions).toEqual([{ key: high }, { key: low }]);
    expect(positions.sort((a, b) => modbus.server.compareCursors(a, b))).toEqual([
      { key: low },
      { key: high },
    ]);
  });

  it("should throw for a position with no name", () => {
    const order: modbus.server.Order = { field: "name", descending: false };
    expect(() =>
      modbus.server.compareCursors({ key: low }, { key: high, name: "a" }, order),
    ).toThrow("a cursor has no name");
  });
});
