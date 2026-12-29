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

  describe("a deleted group", () => {
    const createGroup = async (rackKey = rack.key) =>
      await client.groups.create({
        name: uniqueName("group"),
        parent: { type: "rack", key: rackKey.toString() },
      });
    const newPort = (): serial.port.New => ({
      rack: rack.key,
      name: uniqueName("port"),
      path: `/dev/${uniqueName("tty")}`,
      line: { baudRate: 9600 },
    });

    it("should leave a cached MQTT broker", async () => {
      const { key: rack } = await client.racks.create({
        name: uniqueName("detach"),
        integrations: ["mqtt"],
      });
      const group = await createGroup(rack);
      const { key } = await client.mqtt.brokers.create({
        rack,
        name: uniqueName("broker"),
        address: { host: "mqtt.example.com" },
        group: group.key,
      });
      expect((await client.mqtt.brokers.retrieve({ key })).group).toBe(group.key);
      await client.groups.delete(group.key);
      await expect
        .poll(async () => (await client.mqtt.brokers.retrieve({ key })).group)
        .toBeUndefined();
    });

    it("should keep the status and the fields of a cached device", async () => {
      const group = await createGroup();
      const { key } = await client.serial.ports.create({
        ...newPort(),
        group: group.key,
      });
      // A live query answers from the cache, as an open Console does.
      const live = client.serial.ports.watch({ key, includeStatus: true });
      onTestFinished(live.onChange(() => {}));
      const before = await live.retrieve();
      expect(before.status).toBeDefined();
      expect(before.group).toBe(group.key);
      await client.groups.delete(group.key);
      await expect
        .poll(() => live.getCached())
        .toEqual({ ...before, group: undefined });
    });

    it("should give the changed device to a client that never read it", async () => {
      const group = await createGroup();
      const { key } = await client.serial.ports.create({
        ...newPort(),
        group: group.key,
      });
      const read = await client.serial.ports.create(newPort());
      const other = createTestClient();
      const seen: [string, boolean][] = [];
      onTestFinished(
        other.serial.ports.onSet((port, _, added) => seen.push([port.key, added])),
      );
      await other.serial.ports.retrieve({ key: read.key });
      await waitForStreamLive(other.connection);
      await client.groups.delete(group.key);
      await expect.poll(() => seen).toContainEqual([key, true]);
      expect((await other.serial.ports.retrieve({ key })).group).toBeUndefined();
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
