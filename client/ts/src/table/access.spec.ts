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

import { AccessDeniedError, NotFoundError } from "@/index";
import { project } from "@/project";
import { table } from "@/table";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const client = createTestClient();

const createTable = async () => {
  const proj = await client.projects.create({ name: `test ${id.create()}` });
  return await client.tables.create({ project: proj.key, name: "test" });
};

describe("table", () => {
  describe("access control", () => {
    it("should deny access when no retrieve policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [],
        actions: [],
      });
      const randomTable = await createTable();
      await expect(userClient.tables.retrieve(randomTable.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should allow the caller to retrieve tables with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [table.resourceID("")],
        actions: ["retrieve"],
      });
      const randomTable = await createTable();
      const retrieved = await userClient.tables.retrieve(randomTable.key);
      expect(retrieved.key).toBe(randomTable.key);
      expect(retrieved.name).toBe(randomTable.name);
    });

    it("should allow the caller to create tables with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [table.resourceID(""), project.TYPE_RESOURCE_ID],
        actions: ["create", "update"],
      });
      const proj = await client.projects.create({
        name: `test ${id.create()}`,
      });
      await userClient.tables.create({ project: proj.key, name: "test" });
    });

    it("should deny creating a table in a project the caller cannot update", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [table.resourceID("")],
        actions: ["create"],
      });
      const proj = await client.projects.create({ name: `test ${id.create()}` });
      await expect(
        userClient.tables.create({ project: proj.key, name: "test" }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should deny access when no create policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [table.resourceID("")],
        actions: [],
      });
      const proj = await client.projects.create({
        name: `test ${id.create()}`,
      });
      await expect(
        userClient.tables.create({ project: proj.key, name: "test" }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should allow the caller to delete tables with the correct policy", async () => {
      const randomTable = await createTable();
      const userClient = await createTestClientWithPolicy(client, [
        {
          name: "test",
          objects: [table.resourceID("")],
          actions: ["delete", "retrieve"],
        },
        { name: "test", objects: [project.TYPE_RESOURCE_ID], actions: ["update"] },
      ]);
      await userClient.tables.delete(randomTable.key);
      await expect(userClient.tables.retrieve(randomTable.key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should deny deleting a table from a project the caller cannot update", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [table.resourceID("")],
        actions: ["delete"],
      });
      const randomTable = await createTable();
      await expect(userClient.tables.delete(randomTable.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should deny access when no delete policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [table.resourceID("")],
        actions: [],
      });
      const randomTable = await createTable();
      await expect(userClient.tables.delete(randomTable.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });
  });
});
