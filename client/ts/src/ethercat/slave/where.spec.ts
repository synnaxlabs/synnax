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

import { ethercat } from "@/ethercat";
import { createTestClient, waitForStreamLive } from "@/testutil";
import { vectors } from "@/testutil/vectors";

describe("whereZ", () => {
  const { cases } = vectors.read(
    "ethercatSlaves",
    ethercat.slave.slaveZ,
    ethercat.slave.whereZ,
  );
  it.each(cases)("should parse the where of $name", ({ where }) => {
    expect(ethercat.slave.whereZ.safeParse(where).success).toBe(true);
  });

  it("should reject a where on a field the filter does not have", () => {
    expect(
      ethercat.slave.whereZ.safeParse({ identifier: { eq: "inlet" } }).success,
    ).toBe(false);
  });
});

describe("retrieveRequestZ", () => {
  it("should parse a request that filters by serial", () => {
    const req = ethercat.slave.retrieveRequestZ.parse({
      where: { serial: { eq: 1001 } },
      includeStatus: true,
    });
    expect(req.where).toEqual({ serial: { eq: 1001 } });
    expect(req.includeStatus).toBe(true);
  });

  it("should reject a field the request does not have", () => {
    expect(ethercat.slave.retrieveRequestZ.safeParse({ sortBy: "name" }).success).toBe(
      false,
    );
  });
});

describe("live list order", () => {
  const namesInOrder = async (descending: boolean): Promise<string[]> => {
    const client = createTestClient();
    await client.connect();
    await waitForStreamLive(client.connection);
    const rack = await client.racks.create({ name: `where-order-${id.create()}` });
    const prefix = id.create();
    const names = ["beta", "Alpha", "Gamma"].map((n) => `${prefix}${n}`);
    const list = client.ethercat.slaves.watch({
      where: { name: { in: names } },
      order: { field: "name", descending },
    });
    const close = list.onChange(() => {});
    try {
      await list.retrieve();
      const master = await client.ethercat.masters.create({
        name: "Bus",
        rack: rack.key,
        interface: `e${id.create()}`,
      });
      await client.ethercat.slaves.create(
        names.map((name, i) => ({
          name,
          rack: rack.key,
          master: master.key,
          serial: i + 1,
          vendorId: 2,
          productCode: 203304018,
          revision: 1,
        })),
      );
      const held = () =>
        list.getCached()?.records.map(({ name }) => name.slice(prefix.length)) ?? [];
      await expect.poll(() => held().length).toBe(names.length);
      return held();
    } finally {
      close();
    }
  };

  it("should order names by lower case", async () => {
    expect(await namesInOrder(false)).toEqual(["Alpha", "beta", "Gamma"]);
  });

  it("should reverse the order when descending", async () => {
    expect(await namesInOrder(true)).toEqual(["Gamma", "beta", "Alpha"]);
  });
});
