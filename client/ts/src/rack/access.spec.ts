// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { role } from "@/access/role";
import { AccessDeniedError, NotFoundError } from "@/index";
import { rack } from "@/rack";
import { status } from "@/status";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const client = createTestClient();

describe("rack", () => {
  describe("access control", () => {
    it("should deny access when no retrieve policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [],
        actions: [],
      });
      const randomRack = await client.racks.create({
        name: "test",
      });
      await expect(userClient.racks.retrieve(randomRack.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should allow the caller to retrieve racks with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [rack.resourceID(0)],
        actions: ["retrieve"],
      });
      const randomRack = await client.racks.create({
        name: "test",
      });
      const retrieved = await userClient.racks.retrieve(randomRack.key);
      expect(retrieved.key).toBe(randomRack.key);
      expect(retrieved.name).toBe(randomRack.name);
    });

    it("should allow the caller to create racks with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, [
        { name: "test", objects: [rack.resourceID(0)], actions: ["create"] },
        { name: "test", objects: [status.TYPE_RESOURCE_ID], actions: ["create"] },
        { name: "test", objects: [role.TYPE_RESOURCE_ID], actions: ["retrieve"] },
      ]);
      await userClient.racks.create({
        name: "test",
      });
    });

    it("should deny access when no create policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [rack.resourceID(0)],
        actions: [],
      });
      await expect(
        userClient.racks.create({
          name: "test",
        }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should allow the caller to delete racks with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, [
        {
          name: "test",
          objects: [rack.resourceID(0)],
          actions: ["delete", "retrieve"],
        },
        { name: "test", objects: [status.TYPE_RESOURCE_ID], actions: ["delete"] },
      ]);
      const randomRack = await client.racks.create({
        name: "test",
      });
      await userClient.racks.delete(randomRack.key);
      await expect(userClient.racks.retrieve(randomRack.key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should deny access when no delete policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [rack.resourceID(0)],
        actions: [],
      });
      const randomRack = await client.racks.create({
        name: "test",
      });
      await expect(userClient.racks.delete(randomRack.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should deny the log of a rack to a caller who may only read the rack", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [rack.resourceID(0)],
        actions: ["retrieve"],
      });
      const { key } = await client.racks.create({ name: "test" });
      await expect(userClient.racks.retrieveLog(key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should allow the log of a rack to a caller who may update the rack", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [rack.resourceID(0)],
        actions: ["update"],
      });
      const { key } = await client.racks.create({ name: "test" });
      await expect(userClient.racks.retrieveLog(key)).resolves.toEqual([]);
    });

    it("should deny the update of a Driver to a caller who may only read the rack", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [rack.resourceID(0)],
        actions: ["retrieve"],
      });
      const { key } = await client.racks.create({ name: "test" });
      await expect(userClient.racks.retrieveUpdate(key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
      await expect(
        userClient.racks.requestUpdate(key, { version: "0.63.0", tasks: [] }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });
  });
});
