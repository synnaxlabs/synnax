// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { ethercat } from "@/ethercat";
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
    expect(ethercat.slave.retrieveRequestZ.safeParse({ order: "name" }).success).toBe(
      false,
    );
  });
});
