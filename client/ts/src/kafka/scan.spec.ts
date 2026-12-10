// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { createTestClient } from "@/testutil";

const client = createTestClient();

const SCAN_SCHEMAS = {
  type: z.literal("kafka_scan"),
  config: z.record(z.string(), z.unknown()),
  statusData: z.unknown(),
};

const TIMEOUT = TimeSpan.seconds(10);

const retrieveScanTask = async () => {
  const [rack] = await client.racks.retrieve({ embedded: true, integrations: "kafka" });
  return await client.tasks.retrieve({
    type: SCAN_SCHEMAS.type.value,
    rack: rack.key,
    one: true,
    schemas: SCAN_SCHEMAS,
  });
};

describe("kafka scan task", () => {
  it("should answer a failed connection test with an error", async () => {
    const scanTask = await retrieveScanTask();
    const [rack] = await client.racks.retrieve({
      embedded: true,
      integrations: "kafka",
    });
    const state = await scanTask.executeCommandSync({
      type: "test_connection",
      timeout: TIMEOUT,
      args: {
        cluster: {
          key: uuid.create(),
          name: "Unreachable",
          rack: rack.key,
          brokers: [{ host: "127.0.0.1", port: 1 }],
        },
      },
    });
    expect(state.variant).toBe("error");
    expect(state.message).toBe("Failed to reach broker");
    expect(state.description).toMatch(/^Could not reach 127\.0\.0\.1:1: /);
  });

  it.each(["browse", "sample"])(
    "should answer a %s of a cluster that does not exist with an error",
    async (type) => {
      const scanTask = await retrieveScanTask();
      const state = await scanTask.executeCommandSync({
        type,
        timeout: TIMEOUT,
        args: { cluster: uuid.create(), topics: ["plant/a"] },
      });
      expect(state.variant).toBe("error");
      expect(state.message).toBe("Failed to execute command");
      expect(state.description).toMatch(/not found/);
    },
  );
});
