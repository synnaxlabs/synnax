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
import { rack } from "@/rack";
import { status } from "@/status";
import { task } from "@/task";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const client = createTestClient();

describe("task", () => {
  describe("access control", () => {
    it("should deny access when no retrieve policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [],
        actions: [],
      });
      const rack = await client.racks.create({
        name: "test",
      });
      const randomTask = await rack.createTask({
        name: `test ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });
      await expect(userClient.tasks.retrieve(randomTask.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should allow the caller to retrieve tasks with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [task.resourceID("")],
        actions: ["retrieve"],
      });
      const rack = await client.racks.create({
        name: "test",
      });
      const randomTask = await rack.createTask({
        name: `test ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });
      const retrieved = await userClient.tasks.retrieve(randomTask.key);
      expect(retrieved.key).toBe(randomTask.key);
      expect(retrieved.name).toBe(randomTask.name);
    });

    it("should allow the caller to create tasks with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, [
        {
          name: "test",
          objects: [task.resourceID(""), rack.resourceID(0)],
          actions: ["create", "retrieve"],
        },
        { name: "test", objects: [rack.resourceID(0)], actions: ["update"] },
        { name: "test", objects: [status.TYPE_RESOURCE_ID], actions: ["create"] },
      ]);
      const rck = await client.racks.create({
        name: "test",
      });
      const userRack = await userClient.racks.retrieve(rck.key);
      await userRack.createTask({
        name: `test ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });
    });

    it("should deny access when no create policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [task.resourceID("")],
        actions: [],
      });
      await expect(
        userClient.tasks.create({
          name: `test ${id.create()}`,
          type: "pagerduty_alert",
          config: {},
        }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should allow the caller to delete tasks with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, [
        {
          name: "test",
          objects: [task.resourceID("")],
          actions: ["delete", "retrieve"],
        },
        { name: "test", objects: [status.TYPE_RESOURCE_ID], actions: ["delete"] },
        { name: "test", objects: [rack.resourceID(0)], actions: ["update"] },
      ]);
      const rck = await client.racks.create({
        name: "test",
      });
      const randomTask = await rck.createTask({
        name: `test ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });
      await userClient.tasks.delete(randomTask.key);
      await expect(userClient.tasks.retrieve(randomTask.key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should deny access when no delete policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [task.resourceID("")],
        actions: [],
      });
      const rack = await client.racks.create({
        name: "test",
      });
      const randomTask = await rack.createTask({
        name: `test ${id.create()}`,
        type: "pagerduty_alert",
        config: {},
      });
      await expect(userClient.tasks.delete(randomTask.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });
  });
});
