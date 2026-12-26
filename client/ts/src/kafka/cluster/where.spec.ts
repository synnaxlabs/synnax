// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { group } from "@/group";
import { kafka } from "@/kafka";
import { project } from "@/project";
import { describeCompareCursors } from "@/testutil";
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

const record = (key: string, name: string): kafka.cluster.Cluster =>
  kafka.cluster.clusterZ.parse({
    key,
    rack: 1,
    name,
    brokers: [{ host: "kafka.example.com" }],
  });

describeCompareCursors(kafka.cluster, record);
