// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { rack } from "@/rack";
import { sift } from "@/sift";
import { createTestClient } from "@/testutil";

const client = createTestClient();

describe("sift scan task", () => {
  it("should answer a failed connection test with an error", async () => {
    const embedded = await client.racks.retrieveEmbedded("sift");
    const scanTask = await client.tasks.retrieve({
      type: sift.SCAN_TYPE,
      rack: embedded.key,
      one: true,
    });
    const apiKey = await client.secrets.create({
      name: `Sift API key ${id.create()}`,
      source: "stored",
      value: "sift-key",
    });
    const type = "test_connection";
    // The Core reads the API key only through a grant for this one command.
    const grant = await client.secrets.grant({
      subject: rack.resourceID(embedded.key),
      secrets: [apiKey.key],
      command: {
        task: scanTask.key,
        type,
        args: {
          environment: {
            name: "Unreachable",
            rack: embedded.key,
            address: { host: "127.0.0.1", port: 1 },
            transport: { type: "plaintext" },
            apiKey: apiKey.key,
          },
        },
      },
    });
    const state = await scanTask.executeCommandSync({
      type,
      timeout: TimeSpan.seconds(10),
      args: { grant },
    });
    await client.secrets.delete(apiKey.key);
    expect(state.variant).toBe("error");
    expect(state.message).toBe("Failed to reach Sift");
    expect(state.description).toContain("127.0.0.1:1");
  });
});
