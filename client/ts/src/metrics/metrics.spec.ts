// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { AccessDeniedError } from "@/index";
import { label } from "@/label";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const client = createTestClient();

describe("metrics", () => {
  it("should retrieve the load of the Core", async () => {
    await expect
      .poll(async () => (await client.metrics.retrieveLoad()).memory)
      .toBeGreaterThan(0);
    const load = await client.metrics.retrieveLoad();
    expect(load.memory).toBeLessThanOrEqual(100);
    expect(load.cpu).toBeGreaterThanOrEqual(0);
    expect(load.cpu).toBeLessThanOrEqual(100);
    expect(load.recording.valueOf()).toBeGreaterThanOrEqual(0);
  });

  it("should refuse a user that may not read the metrics", async () => {
    const denied = await createTestClientWithPolicy(client, {
      name: "metrics",
      objects: [label.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
    await expect(denied.metrics.retrieveLoad()).rejects.toThrow(AccessDeniedError);
  });
});
