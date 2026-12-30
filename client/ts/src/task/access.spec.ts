// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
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

    it.each([{ cache: true }, { cache: false }])(
      "should send a command without read access to statuses, with cache $cache",
      async ({ cache }) => {
        const channels = await client.channels.retrieve([
          task.COMMAND_CHANNEL_NAME,
          status.SET_CHANNEL_NAME,
        ]);
        const userClient = await createTestClientWithPolicy(
          client,
          [
            {
              name: "command",
              objects: channels.flatMap(({ key }) => [
                channel.resourceID(key),
                framer.resourceID(key.toString()),
              ]),
              actions: ["create", "retrieve"],
            },
            { name: "tasks", objects: [task.resourceID("")], actions: ["retrieve"] },
          ],
          undefined,
          { cache },
        );
        const r = await client.racks.create({ name: `test ${id.create()}` });
        const owner = rack.resourceID(r.key);
        await client.statuses.set({
          owner,
          name: "Rack Status",
          variant: "success",
          message: "Driver is running",
          details: { running: true },
        });
        const { key } = await r.createTask({
          name: `test ${id.create()}`,
          type: "pagerduty_alert",
          config: {},
        });
        expect(await userClient.statuses.retrieveOwned([owner])).toEqual([]);
        const t = await userClient.tasks.retrieve(key);
        const commands = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
        onTestFinished(() => commands.close());
        // The Core withholds the reply from a caller that cannot read statuses.
        await expect(
          t.executeCommandSync({ type: "scan", timeout: TimeSpan.milliseconds(300) }),
        ).rejects.toThrow("timed out after 300ms");
        const sent: string[] = [];
        while (!sent.includes(key))
          sent.push(
            ...(await commands.read())
              .get(task.COMMAND_CHANNEL_NAME)
              .parseJSON(task.commandZ)
              .map((c) => c.task),
          );
      },
    );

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
