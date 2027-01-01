// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { logix } from "@/logix";

const KEY = "22222222-2222-4222-8222-222222222222";

describe("whereZ", () => {
  it("should parse nested and, or, and not children", () => {
    const where = logix.controller.whereZ.parse({
      and: [{ name: { contains: "PLC" } }],
      or: [{ rack: { eq: 1 } }],
      not: { key: { in: [KEY] } },
    });
    expect(where.and?.[0]?.name).toEqual({ contains: "PLC" });
    expect(where.not?.key).toEqual({ in: [KEY] });
  });

  it("should parse a null child list as absent", () => {
    expect(logix.controller.whereZ.parse({ and: null }).and).toBeUndefined();
  });

  it("should reject a field the filter does not have", () => {
    expect(logix.controller.whereZ.safeParse({ reads: { eq: [] } }).success).toBe(
      false,
    );
  });
});

describe("retrieveRequestZ", () => {
  it("should parse an empty request", () => {
    expect(logix.controller.retrieveRequestZ.parse({})).toEqual({});
  });

  it("should parse a where, a cursor, and a limit", () => {
    const req = logix.controller.retrieveRequestZ.parse({
      where: { name: { eq: "PLC" } },
      after: { key: KEY },
      limit: 10,
    });
    expect(req.where?.name).toEqual({ eq: "PLC" });
    expect(req.limit).toBe(10);
  });

  it("should reject a field the request does not have", () => {
    expect(logix.controller.retrieveRequestZ.safeParse({ reads: [] }).success).toBe(
      false,
    );
  });
});

describe("compareCursors", () => {
  const keys = [uuid.create(), uuid.create()].sort(compare.uuids);
  const low = mustAt(keys, 0);
  const high = mustAt(keys, 1);
  const record = (key: string, name: string): logix.controller.Controller =>
    logix.controller.controllerZ.parse({
      key,
      rack: 1,
      name,
      address: { host: "plc" },
    });

  it("should order names by lower case, then by key", () => {
    const order: logix.controller.Order = { field: "name", descending: false };
    const positions = [
      record(high, "alpha"),
      record(low, "Beta"),
      record(low, "ALPHA"),
    ].map((r) => logix.controller.cursor(r, order));
    positions.sort((a, b) => logix.controller.compareCursors(a, b, order));
    expect(positions).toEqual([
      { key: low, name: "ALPHA" },
      { key: high, name: "alpha" },
      { key: low, name: "Beta" },
    ]);
  });

  it("should reverse the order and the key tie when descending", () => {
    const order: logix.controller.Order = { field: "name", descending: true };
    const early = logix.controller.cursor(record(low, "a"), order);
    const tie = logix.controller.cursor(record(high, "a"), order);
    const late = logix.controller.cursor(record(low, "b"), order);
    expect(
      [early, late, tie].sort((a, b) => logix.controller.compareCursors(a, b, order)),
    ).toEqual([late, tie, early]);
  });

  it("should return 0 for the same position", () => {
    const order: logix.controller.Order = { field: "name", descending: false };
    const a = logix.controller.cursor(record(low, "a"), order);
    expect(logix.controller.compareCursors(a, { ...a }, order)).toBe(0);
  });

  it("should order by key alone with no order", () => {
    const positions = [record(high, "a"), record(low, "b")].map((r) =>
      logix.controller.cursor(r),
    );
    expect(positions).toEqual([{ key: high }, { key: low }]);
    expect(positions.sort((a, b) => logix.controller.compareCursors(a, b))).toEqual([
      { key: low },
      { key: high },
    ]);
  });

  it("should throw for a position with no name", () => {
    const order: logix.controller.Order = { field: "name", descending: false };
    expect(() =>
      logix.controller.compareCursors({ key: low }, { key: high, name: "a" }, order),
    ).toThrow("a cursor has no name");
  });
});
