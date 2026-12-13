// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sleep, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { group } from "@/group";
import { NotFoundError, ValidationError } from "@/index";
import { modbus } from "@/modbus";
import { query } from "@/query";
import { resource } from "@/resource";
import { createTestClient, expectLive, waitForStreamLive } from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const ADDRESS = { host: "localhost", port: 502 };

describe("Modbus server", async () => {
  await other.connect();
  const rack = await client.racks.create({ name: "modbus-server-test" });
  const create = async (name = "PLC"): Promise<modbus.server.Server> =>
    await client.modbus.servers.create({
      rack: rack.key,
      name,
      connection: { transport: "tcp", address: ADDRESS },
    });
  const rename = (name: string): modbus.server.Action =>
    modbus.server.set({ path: ["name"], value: name });

  describe("create", () => {
    it("should store the server with the connection defaults", async () => {
      const s = await create();
      expect(s.connection).toMatchObject({ transport: "tcp", unitId: 255, retries: 1 });
      const retrieved = await client.modbus.servers.retrieve({ key: s.key });
      expect(retrieved).toEqual(s);
    });

    it("should return the server without a status", async () => {
      const s = await create();
      expect(s.status).toBeUndefined();
    });

    it("should create several servers", async () => {
      const servers = await client.modbus.servers.create([
        {
          rack: rack.key,
          name: "A",
          connection: { transport: "tcp", address: ADDRESS },
        },
        {
          rack: rack.key,
          name: "B",
          connection: { transport: "rtu", serialPort: "/dev/ttyUSB0" },
        },
      ]);
      expect(servers.map((s) => s.name)).toEqual(["A", "B"]);
    });

    it("should apply a dispatch sent right after the create", async () => {
      const key = uuid.create();
      const created = client.modbus.servers.create(
        {
          key,
          rack: rack.key,
          name: "PLC",
          connection: { transport: "tcp", address: ADDRESS },
        },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.modbus.servers.dispatch(key, rename("Right after"));
      await created;
      await renamed;
      const retrieved = await client.modbus.servers.retrieve({ key });
      expect(retrieved.name).toBe("Right after");
    });

    it("should throw a ValidationError for a missing rack", async () => {
      await expect(
        client.modbus.servers.create({
          rack: 999_999,
          name: "Bad",
          connection: { transport: "tcp", address: ADDRESS },
        }),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should throw a ValidationError for a key that another server holds", async () => {
      const s = await create();
      await expect(
        client.modbus.servers.create({ ...s, name: "Other" }),
      ).rejects.toSatisfy(ValidationError.matches);
      const retrieved = await client.modbus.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe(s.name);
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic server when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.modbus.servers.create(
          {
            key,
            rack: rack.key,
            name: "Optimistic",
            connection: { transport: "tcp", address: ADDRESS },
          },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.modbus.servers.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the server when a delete fails", async () => {
      const s = await create();
      await expect(
        client.modbus.servers.delete(s.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.modbus.servers.watch(s.key).getCached()).name).toBe(
        s.name,
      );
    });
  });

  describe("retrieve", () => {
    it("should include the status of the server", async () => {
      const s = await create();
      const retrieved = await client.modbus.servers.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(modbus.server.resourceID(s.key));
      expect(retrieved.status?.details.server).toBe(s.key);
    });

    it("should update the status of a cached server", async () => {
      const s = await create();
      const params = { key: s.key, includeStatus: true };
      onTestFinished(client.modbus.servers.watch(params).onChange(() => {}));
      await client.modbus.servers.retrieve(params);
      await client.statuses.set({
        owner: modbus.server.resourceID(s.key),
        name: s.name,
        variant: "success",
        message: "Server connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, server: s.key, connected: true },
      });
      await expect
        .poll(() => {
          const cached = client.modbus.servers.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Server connected");
    });

    it("should include the statuses of a filtered list", async () => {
      const s = await create();
      const servers = await client.modbus.servers.retrieve({
        rack: rack.key,
        includeStatus: true,
      });
      const listed = servers.find(({ key }) => key === s.key);
      expect(listed?.status?.owner).toEqual(modbus.server.resourceID(s.key));
    });

    it("should update the status of a server in a watched list", async () => {
      const s = await create();
      const list = client.modbus.servers.watch({ rack: rack.key, includeStatus: true });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.statuses.set({
        owner: modbus.server.resourceID(s.key),
        name: s.name,
        variant: "warning",
        message: "Listed server degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, server: s.key, connected: false },
      });
      await expect
        .poll(
          () =>
            list.getCached()?.records.find(({ key }) => key === s.key)?.status?.message,
        )
        .toBe("Listed server degraded");
    });

    it("should filter servers by rack", async () => {
      const s = await create();
      const servers = await client.modbus.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ key }) => key)).toContain(s.key);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.modbus.servers.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("order", () => {
    const createNamed = async (
      r: number,
      names: string[],
    ): Promise<modbus.server.Server[]> =>
      await client.modbus.servers.create(
        names.map((name): modbus.server.New => ({
          rack: r,
          name,
          connection: { transport: "tcp", address: ADDRESS },
        })),
      );

    it("should retrieve servers by name, ignoring case", async () => {
      const r = await client.racks.create({ name: "modbus-order" });
      await createNamed(r.key, ["beta", "Alpha", "gamma"]);
      const servers = await client.modbus.servers.retrieve({
        rack: r.key,
        order: { field: "name" },
      });
      expect(servers.map(({ name }) => name)).toEqual(["Alpha", "beta", "gamma"]);
    });

    it("should place a created server in a watched list by name", async () => {
      const r = await client.racks.create({ name: "modbus-order-watch" });
      await createNamed(r.key, ["alpha", "Gamma"]);
      const list = client.modbus.servers.watch({
        rack: r.key,
        order: { field: "name", descending: true },
      });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await createNamed(r.key, ["Beta"]);
      await expect
        .poll(() => list.getCached()?.records.map(({ name }) => name))
        .toEqual(["Gamma", "Beta", "alpha"]);
    });
  });

  describe("dispatch", () => {
    it("should keep edits to different fields from separate dispatches", async () => {
      const s = await create();
      await client.modbus.servers.dispatch(s.key, rename("Renamed"));
      await client.modbus.servers.dispatch(
        s.key,
        modbus.server.set({ path: ["connection", "unit_id"], value: 7 }),
      );
      const retrieved = await client.modbus.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.connection).toMatchObject({ transport: "tcp", unitId: 7 });
    });

    it("should apply the actions to the cached server before the Core replies", async () => {
      const s = await create();
      await client.modbus.servers.retrieve({ key: s.key });
      const sent = client.modbus.servers.dispatch(s.key, rename("Pending"));
      expect(expectLive(client.modbus.servers.watch(s.key).getCached()).name).toBe(
        "Pending",
      );
      await sent;
    });

    it("should roll the cached server back when the Core refuses", async () => {
      const s = await create();
      await client.modbus.servers.retrieve({ key: s.key });
      await expect(client.modbus.servers.dispatch(s.key, rename(""))).rejects.toSatisfy(
        ValidationError.matches,
      );
      expect(expectLive(client.modbus.servers.watch(s.key).getCached()).name).toBe(
        s.name,
      );
    });

    it("should refuse an action the cached server cannot hold", async () => {
      const s = await create();
      await client.modbus.servers.retrieve({ key: s.key });
      await expect(
        client.modbus.servers.dispatch(
          s.key,
          modbus.server.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow();
      expect((await client.modbus.servers.retrieve({ key: s.key })).key).toBe(s.key);
    });

    it("should throw a ValidationError for an invalid result", async () => {
      const s = await create();
      await expect(client.modbus.servers.dispatch(s.key, rename(""))).rejects.toSatisfy(
        ValidationError.matches,
      );
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.modbus.servers.dispatch(uuid.create(), rename("Missing")),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the server", async () => {
      const s = await create();
      await client.modbus.servers.delete(s.key);
      await expect(client.modbus.servers.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a server another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.modbus.servers.onSet((server) => seen.push(server.key));
      const s = await create();
      await expect.poll(() => seen).toContain(s.key);
      stop();
    });

    it("should receive a server another client renames", async () => {
      const s = await create();
      await other.modbus.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.modbus.servers.onSet((server) => seen.push(server.name));
      await client.modbus.servers.dispatch(s.key, rename("Streamed"));
      await expect.poll(() => seen).toContain("Streamed");
      stop();
    });

    it("should drop a server another client deletes", async () => {
      const s = await create();
      await other.modbus.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.modbus.servers.onDelete((key) => deleted.push(key));
      await client.modbus.servers.delete(s.key);
      await expect.poll(() => deleted).toContain(s.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a server in a subscribed search", async () => {
      const token = `modbus${Math.random().toString(36).slice(2)}`;
      const s = await create(token);
      const params = { searchTerm: token, types: ["modbus_server" as const] };
      expect(await client.resources.search(params)).toHaveLength(1);
      const list = client.resources.watch(params);
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.modbus.servers.dispatch(s.key, rename(`${token} renamed`));
      const key = resource.idToString(modbus.server.resourceID(s.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${token} renamed`);
    });
  });

  describe("group", () => {
    it("should move a server into a group of its rack and back out", async () => {
      const rackID = { type: "rack" as const, key: String(rack.key) };
      const g = await client.groups.create({ name: "Pumps", parent: rackID });
      const { key } = await create();
      const id = modbus.server.resourceID(key);
      await client.batch.send(
        client.groups.moveRequests([id], group.resourceID(g.key)),
      );
      expect((await client.modbus.servers.retrieve({ key })).group).toEqual(g.key);
      const grouped = await client.modbus.servers.retrieve({
        where: { groups: [g.key] },
      });
      expect(grouped.map((r) => r.key)).toEqual([key]);
      const loose = await client.modbus.servers.retrieve({
        where: { rack: { eq: rack.key }, grouped: false },
      });
      expect(loose.map((r) => r.key)).not.toContain(key);
      await client.batch.send(client.groups.moveRequests([id], rackID));
      expect((await client.modbus.servers.retrieve({ key })).group).toBeUndefined();
    });
  });
});
