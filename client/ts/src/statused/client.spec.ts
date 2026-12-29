// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import type { can } from "@/can";
import { http } from "@/http";
import type { query } from "@/query";
import { serial } from "@/serial";
import { createTestClient, waitForStreamLive } from "@/testutil";

const client = createTestClient();

describe("statused.Client", async () => {
  const rack = await client.racks.create({ name: "statused-client-test" });
  const createPort = async (): Promise<serial.port.Port> =>
    await client.serial.ports.create({
      rack: rack.key,
      name: uniqueName("Scale"),
      path: "/dev/ttyUSB0",
      line: { baudRate: 9600 },
    });
  const createServer = async (): Promise<http.server.Server> =>
    await client.http.servers.create({
      rack: rack.key,
      name: uniqueName("Weather API"),
      address: { host: "weather.example.com" },
    });

  describe("create", () => {
    it("should leave the status of a keyed create to a later retrieve", async () => {
      const port = await createPort();
      expect(port.status).toBeUndefined();
      const retrieved = await client.serial.ports.retrieve({
        key: port.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(serial.port.resourceID(port.key));
    });

    it("should leave the status of an unkeyed create to a later retrieve", async () => {
      const server = await createServer();
      expect(server.status).toBeUndefined();
      const retrieved = await client.http.servers.retrieve({
        key: server.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(http.server.resourceID(server.key));
    });
  });

  describe("a deleted channel", () => {
    const createChannel = async () =>
      await client.channels.create({
        name: uniqueName("detached"),
        dataType: "float64",
        virtual: true,
      });

    it("should leave a cached MQTT broker", async () => {
      const { key: rack } = await client.racks.create({
        name: uniqueName("detach"),
        integrations: ["mqtt"],
      });
      const channel = await createChannel();
      const { key } = await client.mqtt.brokers.create({
        rack,
        name: uniqueName("broker"),
        address: { host: "mqtt.example.com" },
        writes: [{ type: "message", topic: "plant/pump", channel: channel.key }],
      });
      expect((await client.mqtt.brokers.retrieve({ key })).writes).toHaveLength(1);
      await client.channels.delete(channel.key);
      await expect
        .poll(async () => (await client.mqtt.brokers.retrieve({ key })).writes)
        .toEqual([]);
    });

    it("should leave a cached CAN bus", async () => {
      const channel = await createChannel();
      const { key } = await client.can.buses.create({
        rack: rack.key,
        name: uniqueName("bus"),
        adapter: { backend: "socketcan", interface: "can0" },
        writes: { "m#s": { channel: channel.key } },
      });
      const { writes } = await client.can.buses.retrieve({ key });
      expect(writes["m#s"].channel).toBe(channel.key);
      await client.channels.delete(channel.key);
      await expect
        .poll(async () => (await client.can.buses.retrieve({ key })).writes["m#s"])
        .toEqual({ channel: 0 });
    });

    it("should keep the status and the group of a cached device", async () => {
      const channel = await createChannel();
      const group = await client.groups.create({
        name: uniqueName("group"),
        parent: { type: "rack", key: rack.key.toString() },
      });
      const { key } = await client.serial.ports.create({
        rack: rack.key,
        name: uniqueName("port"),
        group: group.key,
        path: `/dev/${uniqueName("tty")}`,
        line: { baudRate: 9600 },
        writes: { "m#s": { channel: channel.key } },
      });
      // A live query answers from the cache, as an open Console does.
      const live = client.serial.ports.watch({ key, includeStatus: true });
      onTestFinished(live.onChange(() => {}));
      const before = await live.retrieve();
      expect(before.status).toBeDefined();
      expect(before.group).toBe(group.key);
      await client.channels.delete(channel.key);
      await expect
        .poll(() => live.getCached())
        .toEqual({ ...before, writes: { "m#s": { channel: 0 } } });
    });

    it("should give the changed device to a client that never read it", async () => {
      const channel = await createChannel();
      const newBus = (): can.bus.New => ({
        rack: rack.key,
        name: uniqueName("bus"),
        adapter: { backend: "socketcan", interface: "can0" },
      });
      const { key } = await client.can.buses.create({
        ...newBus(),
        writes: { "m#s": { channel: channel.key } },
      });
      const read = await client.can.buses.create(newBus());
      const other = createTestClient();
      const seen: [string, boolean][] = [];
      onTestFinished(
        other.can.buses.onSet((bus, _, added) => seen.push([bus.key, added])),
      );
      await other.can.buses.retrieve({ key: read.key });
      await waitForStreamLive(other.connection);
      await client.channels.delete(channel.key);
      await expect.poll(() => seen).toContainEqual([key, true]);
      const { writes } = await other.can.buses.retrieve({ key });
      expect(writes["m#s"]).toEqual({ channel: 0 });
    });
  });

  describe("onSet", () => {
    it("should pass where the set came from and whether it is new", async () => {
      const seen: [string, query.SetOrigin, boolean][] = [];
      onTestFinished(
        client.serial.ports.onSet((port, origin, added) =>
          seen.push([port.key, origin, added]),
        ),
      );
      const port = await createPort();
      expect(seen).toContainEqual([port.key, "local", true]);
    });
  });
});
