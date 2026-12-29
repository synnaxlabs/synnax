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
import type { modbus } from "@/modbus";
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
    const newServer = (): modbus.server.New => ({
      rack: rack.key,
      name: uniqueName("plc"),
      connection: { transport: "tcp", address: { host: "127.0.0.1" } },
    });

    /** Creates a server that reads coil 0 into a new channel. */
    const createHolder = async (group?: string) => {
      const ch = await client.channels.create({
        name: uniqueName("detached"),
        dataType: "float64",
        virtual: true,
      });
      const server = await client.modbus.servers.create({
        ...newServer(),
        group,
        reads: [{ location: { table: "coil", address: 0 }, channel: ch.key }],
      });
      return { ch, key: server.key };
    };

    it("should leave a cached device", async () => {
      const { ch, key } = await createHolder();
      expect((await client.modbus.servers.retrieve({ key })).reads).toHaveLength(1);
      await client.channels.delete(ch.key);
      await expect
        .poll(async () => (await client.modbus.servers.retrieve({ key })).reads)
        .toEqual([]);
    });

    it("should keep the status and the group of a cached device", async () => {
      const group = await client.groups.create({
        name: uniqueName("group"),
        parent: { type: "rack", key: rack.key.toString() },
      });
      const { ch, key } = await createHolder(group.key);
      // A live query answers from the cache, as an open Console does.
      const live = client.modbus.servers.watch({ key, includeStatus: true });
      onTestFinished(live.onChange(() => {}));
      const before = await live.retrieve();
      expect(before.status).toBeDefined();
      expect(before.group).toBe(group.key);
      await client.channels.delete(ch.key);
      await expect.poll(() => live.getCached()).toEqual({ ...before, reads: [] });
    });

    it("should give the changed device to a client that never read it", async () => {
      const { ch, key } = await createHolder();
      const read = await client.modbus.servers.create(newServer());
      const other = createTestClient();
      const seen: [string, boolean][] = [];
      onTestFinished(
        other.modbus.servers.onSet((server, _, added) =>
          seen.push([server.key, added]),
        ),
      );
      await other.modbus.servers.retrieve({ key: read.key });
      await waitForStreamLive(other.connection);
      await client.channels.delete(ch.key);
      await expect.poll(() => seen).toContainEqual([key, true]);
      expect((await other.modbus.servers.retrieve({ key })).reads).toEqual([]);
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
