// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import type { policy } from "@/access/policy";
import { channel } from "@/channel";
import { framer } from "@/framer";
import { AccessDeniedError, NotFoundError, ValidationError } from "@/index";
import {
  createEmptyRole,
  createTestClient,
  createTestClientAs,
  createTestClientWithPolicy,
  createTestUser,
} from "@/testutil";

const client = createTestClient();

describe("channel", () => {
  describe("access control", () => {
    it("should deny access when no matching policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [],
        actions: [],
      });
      const randomChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      await expect(userClient.channels.retrieve(randomChannel.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should allow the caller to retrieve channels with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0)],
        actions: ["retrieve"],
      });
      const randomChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const retrieved = await userClient.channels.retrieve(randomChannel.key);
      expect(retrieved.key).toBe(randomChannel.key);
      expect(retrieved.name).toBe(randomChannel.name);
      expect(retrieved.dataType.equals(randomChannel.dataType)).toBe(true);
    });

    it("should make a calculation readable only to a caller who can retrieve it", async () => {
      const calculated = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 1",
      });
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0)],
        actions: ["retrieve"],
      });
      const hidden = await userClient.channels.retrieve(calculated.key);
      expect(hidden.calculated).toBe(true);
      expect(channel.isCalculationReadable(hidden.payload)).toBe(false);
      expect(
        await userClient.calculations.retrieve({
          output: calculated.key,
          includeStatus: true,
        }),
      ).toEqual([]);
      const shown = await client.channels.retrieve(calculated.key);
      expect(channel.isCalculationReadable(shown.payload)).toBe(true);
    });

    it("should allow the caller to create channels with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0)],
        actions: ["create"],
      });
      await userClient.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
    });

    it("should deny access when no create policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0)],
        actions: ["retrieve"],
      });
      await expect(
        userClient.channels.create({
          name: id.create(),
          dataType: DataType.FLOAT32,
          virtual: true,
        }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should allow the caller to delete channels with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0)],
        actions: ["delete", "retrieve"],
      });
      const randomChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      await userClient.channels.delete(randomChannel.key);
      await expect(userClient.channels.retrieve(randomChannel.key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should deny access when no delete policy exists", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0)],
        actions: ["retrieve"],
      });
      const randomChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      await expect(userClient.channels.delete(randomChannel.key)).rejects.toSatisfy(
        AccessDeniedError.matches,
      );
    });

    it("should not name a task the caller cannot retrieve", async () => {
      const ch = await client.channels.create({
        name: id.create(),
        leaseholder: 1,
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      const rack = await client.racks.create({ name: "test" });
      const device = await client.modbus.servers.create({
        rack: rack.key,
        name: "plc",
        connection: { transport: "tcp", address: { host: "127.0.0.1" } },
      });
      const task = await rack.createTask({
        name: "read",
        type: "modbus_read",
        config: {
          device: device.key,
          channels: [{ type: "coil", key: "coil", channel: ch.key }],
        },
      });
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.TYPE_RESOURCE_ID],
        actions: ["retrieve", "delete"],
      });
      const deleted = userClient.channels.delete(ch.key);
      await expect(deleted).rejects.toThrow(
        new ValidationError(
          `cannot delete channel ${ch.name} because the task that uses it is not ` +
            "visible to you; ask someone who can see it to remove the use",
        ),
      );
      await expect(deleted).rejects.not.toThrow(task.key);
      await client.tasks.delete(task.key);
      await client.channels.delete(ch.key);
    });

    it("should refresh the other channels and drop a channel the caller lost on a reconcile", async () => {
      const [kept, lost] = await client.channels.create([
        { name: `ch_${id.create()}`, dataType: DataType.FLOAT32, virtual: true },
        { name: `ch_${id.create()}`, dataType: DataType.FLOAT32, virtual: true },
      ]);
      const r = await createEmptyRole(client);
      const [, cut] = await client.access.policies.create(
        [kept, lost].map((ch): policy.New => ({
          name: ch.name,
          role: r.key,
          objects: [channel.resourceID(ch.key)],
          actions: ["retrieve"],
        })),
      );
      const u = await createTestUser(client, { role: r.key });
      const userClient = createTestClientAs(u.username, u.password);
      await userClient.channels.retrieve([kept.key, lost.key]);
      await client.access.policies.delete(cut.key);
      // A change that the client missed leaves its cached channel stale.
      userClient.channels.store.set([
        new channel.Channel({ ...kept.payload, name: `ch_${id.create()}` }),
      ]);
      await userClient.channels.store.reconcile();
      expect(userClient.channels.store.get(kept.key)?.name).toEqual(kept.name);
      expect(userClient.channels.store.status(lost.key)).toEqual("unknown");
    });
  });

  describe("access changes", () => {
    it("should read a channel again once the caller regains access to it", async () => {
      const ch = await client.channels.create({
        name: `ch_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const r = await createEmptyRole(client);
      // Lets the caller open the change stream and retrieve every channel.
      const grant = async () =>
        await client.access.policies.create({
          name: "stream",
          role: r.key,
          objects: [channel.TYPE_RESOURCE_ID, framer.TYPE_RESOURCE_ID],
          actions: ["retrieve"],
        });
      const granted = await grant();
      const { username, password } = await createTestUser(client, { role: r.key });
      const restricted = createTestClientAs(username, password);
      onTestFinished(async () => await restricted.close());
      await restricted.connect();
      expect((await restricted.channels.retrieve(ch.key)).name).toEqual(ch.name);
      await client.access.policies.delete(granted.key);
      const renamed = `ch_${id.create()}`;
      await client.channels.rename(ch.key, renamed);
      await grant();
      await expect
        .poll(async () => (await restricted.channels.retrieve(ch.key)).name, {
          timeout: 5000,
        })
        .toEqual(renamed);
      expect(restricted.channels.store.get(ch.key)?.name).toEqual(renamed);
      await expect(restricted.channels.retrieve(ch.name)).rejects.toSatisfy(
        NotFoundError.matches,
      );
    });
  });
});
