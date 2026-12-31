// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { sift } from "@/sift";
import { createTestClient, namesInOrder } from "@/testutil";
import { vectors } from "@/testutil/vectors";

describe("whereZ", () => {
  const { cases } = vectors.read(
    "siftEnvironments",
    sift.environment.environmentZ,
    sift.environment.whereZ,
  );
  it.each(cases)("should parse the where of $name", ({ where }) => {
    expect(sift.environment.whereZ.safeParse(where).success).toBe(true);
  });

  it("should reject a where on a field the filter does not have", () => {
    expect(sift.environment.whereZ.safeParse({ address: { eq: "x" } }).success).toBe(
      false,
    );
  });
});

describe("live list order", () => {
  const listOrder = async (
    order: sift.environment.Order | undefined,
  ): Promise<string[]> =>
    await namesInOrder(
      createTestClient(),
      (client) => client.sift.environments,
      async (client, names) => {
        const rack = await client.racks.create({
          name: `where-order-${id.create()}`,
          integrations: ["sift"],
        });
        const apiKey = await client.secrets.create({
          name: `Sift API key ${id.create()}`,
          source: "stored",
          value: "sift-key",
        });
        await client.sift.environments.create(
          names.map((name) => ({
            name,
            rack: rack.key,
            address: { host: "api.siftstack.com" },
            apiKey: apiKey.key,
          })),
        );
      },
      ["beta", "Alpha", "gamma"],
      order,
    );

  it("should order names by lower case", async () => {
    expect(await listOrder({ field: "name", descending: false })).toEqual([
      "Alpha",
      "beta",
      "gamma",
    ]);
  });

  it("should reverse the order when descending", async () => {
    expect(await listOrder({ field: "name", descending: true })).toEqual([
      "gamma",
      "beta",
      "Alpha",
    ]);
  });
});
