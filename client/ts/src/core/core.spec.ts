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

import { core } from "@/core";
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

  describe("retrieveBackup", () => {
    it("should return a tar archive of the key-value store", async () => {
      const stream = await client.core.retrieveBackup();
      const archive = new Uint8Array(await new Response(stream).arrayBuffer());
      // The first field of a tar archive is the name of its first entry.
      expect(new TextDecoder().decode(archive.slice(0, 3))).toBe("kv/");
    });

    it("should need create on the backups", async () => {
      const reader = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [core.BACKUP_RESOURCE_ID],
        actions: ["retrieve"],
      });
      await expect(reader.core.retrieveBackup()).rejects.toThrow(AccessDeniedError);
    });
  });
});
