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
    "ethercatMasters",
    ethercat.master.masterZ,
    ethercat.master.whereZ,
  );
  it.each(cases)("should parse the where of $name", ({ where }) => {
    expect(ethercat.master.whereZ.safeParse(where).success).toBe(true);
  });

  it("should reject a where on a field the filter does not have", () => {
    expect(
      ethercat.master.whereZ.safeParse({ networkName: { eq: "Ethernet 2" } }).success,
    ).toBe(false);
  });
});

describe("retrieveRequestZ", () => {
  it("should parse a request that filters by interface", () => {
    const req = ethercat.master.retrieveRequestZ.parse({
      where: { interface: { eq: "eth0" } },
      includeStatus: true,
    });
    expect(req.where).toEqual({ interface: { eq: "eth0" } });
    expect(req.includeStatus).toBe(true);
  });

  it("should reject a field the request does not have", () => {
    expect(ethercat.master.retrieveRequestZ.safeParse({ sortBy: "name" }).success).toBe(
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
    const list = client.ethercat.masters.watch({
      where: { name: { in: names } },
      order: { field: "name", descending },
    });
    const close = list.onChange(() => {});
    try {
      await list.retrieve();
      await client.ethercat.masters.create(
        names.map((name) => ({ name, rack: rack.key, interface: `e${id.create()}` })),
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
