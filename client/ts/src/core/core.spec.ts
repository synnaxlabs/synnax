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

import { AccessDeniedError, ValidationError } from "@/index";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const client = createTestClient();

describe("core", () => {
  describe("rename", () => {
    it("should show the name in the connection status of a client", async () => {
      const name = `Core ${id.create()}`;
      await client.core.rename(name);
      await expect.poll(() => client.connection.status.details.coreName).toBe(name);
      const other = createTestClient();
      const status = await other.connect();
      expect(status.details.coreName).toBe(name);
      await other.close();
    });

    it.each([
      ["empty", ""],
      ["too long", "a".repeat(257)],
    ])("should refuse a name that is %s", async (_, name) => {
      await expect(client.core.rename(name)).rejects.toSatisfy(ValidationError.matches);
    });

    it("should need update on the Core", async () => {
      const reader = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [{ type: "builtin", key: "core" }],
        actions: ["retrieve"],
      });
      await expect(reader.core.rename("Core B")).rejects.toThrow(AccessDeniedError);
    });
  });
});
