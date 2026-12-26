// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { AccessDeniedError, NotFoundError, type Synnax } from "@/index";
import { installation } from "@/installation";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const client = createTestClient();

// The Core of these specs starts from a terminal, so it is no service.
const REFUSED: [string, (client: Synnax) => Promise<unknown>][] = [
  ["the log", async (client) => await client.installation.retrieveLog()],
  ["a support file", async (client) => await client.installation.retrieveSupportFile()],
  ["a restart", async (client) => await client.installation.restart()],
  ["an update", async (client) => await client.installation.update("99.0.0")],
  [
    "the start of an update that waits",
    async (client) => await client.installation.resumeUpdate(),
  ],
  [
    "the end of an update that waits",
    async (client) => await client.installation.cancelUpdate(),
  ],
];

describe("installation", () => {
  it("should return null for a Core that does not run as a service", async () => {
    await expect(client.installation.retrieve()).resolves.toBeNull();
  });

  it.each(REFUSED)("should refuse %s of such a Core", async (_, call) => {
    await expect(call(client)).rejects.toThrow(NotFoundError);
  });

  it.each([
    ["the state", async (client: Synnax) => await client.installation.retrieve()],
    ...REFUSED,
  ])("should refuse %s to a user that can only read it", async (_, call) => {
    const reader = await createTestClientWithPolicy(client, {
      name: "test",
      objects: [installation.RESOURCE_ID],
      actions: ["retrieve"],
    });
    await expect(call(reader)).rejects.toThrow(AccessDeniedError);
  });
});
