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

import { group } from "@/group";
import { kafka } from "@/kafka";
import { project } from "@/project";
import { vectors } from "@/testutil/vectors";

const LINES = { ...group.MEMBER_LINES, ...project.MEMBER_LINES };

describe("whereZ", () => {
  const { records, cases } = vectors.read(
    "kafkaClusters",
    kafka.cluster.clusterZ,
    kafka.cluster.whereZ,
  );

  it.each(cases)("should parse the where of $name", ({ where }) => {
    expect(kafka.cluster.whereZ.safeParse(where).success).toBe(true);
  });

  it.each(cases.filter(({ serverComputed }) => serverComputed !== true))(
    "should match the records of $name",
    ({ where, expected }) => {
      const parsed = kafka.cluster.whereZ.parse(where);
      const matched = records
        .filter(([, record]) => kafka.cluster.matches(LINES, record, parsed))
        .map(([alias]) => alias);
      expect(matched.sort()).toEqual([...expected].sort());
    },
  );

  it("should reject a where on a field the filter does not have", () => {
    expect(kafka.cluster.whereZ.safeParse({ brokers: { eq: [] } }).success).toBe(false);
  });
});

describe("retrieveRequestZ", () => {
  it("should parse a request that filters by name", () => {
    const req = kafka.cluster.retrieveRequestZ.parse({
      where: { name: { contains: "Plant" } },
      includeStatus: true,
    });
    expect(req.where).toEqual({ name: { contains: "Plant" } });
    expect(req.includeStatus).toBe(true);
  });

  it("should reject a field the request does not have", () => {
    expect(kafka.cluster.retrieveRequestZ.safeParse({ color: "red" }).success).toBe(
      false,
    );
  });
});

describe("compareCursors", () => {
  const [low, high] = [uuid.create(), uuid.create()].sort(compare.uuids);
  const record = (key: string, name: string): kafka.cluster.Cluster =>
    kafka.cluster.clusterZ.parse({
      key,
      rack: 1,
      name,
      brokers: [{ host: "kafka.example.com" }],
    });

  it("should order names by lower case, then by key", () => {
    const order: kafka.cluster.Order = { field: "name", descending: false };
    const positions = [
      record(high, "alpha"),
      record(low, "Beta"),
      record(low, "ALPHA"),
    ].map((r) => kafka.cluster.cursor(r, order));
    positions.sort((a, b) => kafka.cluster.compareCursors(a, b, order));
    expect(positions).toEqual([
      { key: low, name: "ALPHA" },
      { key: high, name: "alpha" },
      { key: low, name: "Beta" },
    ]);
  });

  it("should reverse the order and the key tie when descending", () => {
    const order: kafka.cluster.Order = { field: "name", descending: true };
    const early = kafka.cluster.cursor(record(low, "a"), order);
    const tie = kafka.cluster.cursor(record(high, "a"), order);
    const late = kafka.cluster.cursor(record(low, "b"), order);
    expect(
      [early, late, tie].sort((a, b) => kafka.cluster.compareCursors(a, b, order)),
    ).toEqual([late, tie, early]);
  });

  it("should return 0 for the same position", () => {
    const order: kafka.cluster.Order = { field: "name", descending: false };
    const a = kafka.cluster.cursor(record(low, "a"), order);
    expect(kafka.cluster.compareCursors(a, { ...a }, order)).toBe(0);
  });

  it("should order by key alone with no order", () => {
    const positions = [record(high, "a"), record(low, "b")].map((r) =>
      kafka.cluster.cursor(r),
    );
    expect(positions).toEqual([{ key: high }, { key: low }]);
    expect(positions.sort((a, b) => kafka.cluster.compareCursors(a, b))).toEqual([
      { key: low },
      { key: high },
    ]);
  });

  it("should throw for a position with no name", () => {
    const order: kafka.cluster.Order = { field: "name", descending: false };
    expect(() =>
      kafka.cluster.compareCursors({ key: low }, { key: high, name: "a" }, order),
    ).toThrow("a cursor has no name");
  });
});
