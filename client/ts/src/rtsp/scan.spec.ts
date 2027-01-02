// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { createTestClient } from "@/testutil";

const client = createTestClient();

describe("rtsp scan task", () => {
  it("should answer a failed connection test with an error", async () => {
    const rack = await client.racks.retrieveEmbedded("rtsp");
    const scanTask = await client.tasks.retrieve({
      type: "rtsp_scan",
      rack: rack.key,
      one: true,
    });
    const state = await scanTask.executeCommandSync({
      type: "test_connection",
      timeout: TimeSpan.seconds(10),
      args: {
        camera: {
          name: "Unreachable",
          rack: rack.key,
          address: { host: "127.0.0.1", port: 1 },
        },
      },
    });
    expect(state.variant).toBe("error");
    expect(state.message).toBe("Failed to reach camera");
    expect(state.description).toMatch(/camera at 127\.0\.0\.1:1 failed/);
  });
});
