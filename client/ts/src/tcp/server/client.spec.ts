// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { group } from "@/group";
import { NotFoundError, ValidationError } from "@/index";
import { query } from "@/query";
import { resource } from "@/resource";
import { tcp } from "@/tcp";
import { createTestClient, expectLive, waitForStreamLive } from "@/testutil";

const client = createTestClient();
const other = createTestClient();

describe("TCP server", async () => {
  await other.connect();
  const rack = await client.racks.create({ name: "tcp-server-test" });
  const createNew = (name = "PLC"): tcp.server.New => ({
    rack: rack.key,
    name,
    address: { host: "10.0.0.2", port: 502 },
  });
  const create = async (name?: string): Promise<tcp.server.Server> =>
    await client.tcp.servers.create(createNew(name));

  describe("create", () => {
    it("should mint a key and store the server", async () => {
      const s = await create();
      expect(s.key).not.toBe("");
      expect(await client.tcp.servers.retrieve({ key: s.key })).toEqual(s);
    });

    it("should create several servers", async () => {
      const servers = await client.tcp.servers.create([createNew("A"), createNew("B")]);
      expect(servers.map((s) => s.name)).toEqual(["A", "B"]);
    });

    it("should apply a dispatch sent right after the create", async () => {
      const key = uuid.create();
      const created = client.tcp.servers.create(
        { ...createNew(), key },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.tcp.servers.dispatch(
        key,
        tcp.server.set({ path: ["name"], value: "Right after" }),
      );
      await created;
      await renamed;
      const retrieved = await client.tcp.servers.retrieve({ key });
      expect(retrieved.name).toBe("Right after");
    });

    it("should throw a ValidationError for a key that another server holds", async () => {
      const s = await create();
      await expect(
        client.tcp.servers.create({ ...s, name: "Other" }),
      ).rejects.toSatisfy(ValidationError.matches);
      const retrieved = await client.tcp.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe(s.name);
    });

    it("should throw a ValidationError for a missing rack", async () => {
      await expect(
        client.tcp.servers.create({ ...createNew(), rack: 999_999 }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the server", async () => {
      const s = await create();
      const retrieved = await client.tcp.servers.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(tcp.server.resourceID(s.key));
    });

    it("should update the status of a cached server", async () => {
      const s = await create();
      const params = { key: s.key, includeStatus: true };
      onTestFinished(client.tcp.servers.watch(params).onChange(() => {}));
      await client.tcp.servers.retrieve(params);
      await client.statuses.set({
        owner: tcp.server.resourceID(s.key),
        name: s.name,
        variant: "success",
        message: "Connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, server: s.key },
      });
      await expect
        .poll(() => {
          const cached = client.tcp.servers.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Connected");
    });

    it("should update the status of a server in a watched list", async () => {
      const s = await create();
      const list = client.tcp.servers.watch({ rack: rack.key, includeStatus: true });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.statuses.set({
        owner: tcp.server.resourceID(s.key),
        name: s.name,
        variant: "warning",
        message: "Degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, server: s.key },
      });
      await expect
        .poll(
          () =>
            list.getCached()?.records.find(({ key }) => key === s.key)?.status?.message,
        )
        .toBe("Degraded");
    });

    it("should filter servers by rack", async () => {
      const s = await create();
      const servers = await client.tcp.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ key }) => key)).toContain(s.key);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(client.tcp.servers.retrieve({ key: uuid.create() })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("order", () => {
    const createNamed = async (
      r: number,
      names: string[],
    ): Promise<tcp.server.Server[]> =>
      await client.tcp.servers.create(
        names.map((name): tcp.server.New => ({
          rack: r,
          name,
          address: { host: "10.0.0.2", port: 502 },
        })),
      );

    it("should retrieve servers by name, ignoring case", async () => {
      const r = await client.racks.create({ name: "tcp-order" });
      await createNamed(r.key, ["beta", "Alpha", "gamma"]);
      const servers = await client.tcp.servers.retrieve({
        rack: r.key,
        order: { field: "name" },
      });
      expect(servers.map(({ name }) => name)).toEqual(["Alpha", "beta", "gamma"]);
    });

    it("should place a created server in a watched list by name", async () => {
      const r = await client.racks.create({ name: "tcp-order-watch" });
      await createNamed(r.key, ["alpha", "Gamma"]);
      const list = client.tcp.servers.watch({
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

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic server when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.tcp.servers.create({ ...createNew(), key }, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.tcp.servers.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the server when a delete fails", async () => {
      const s = await create();
      await expect(
        client.tcp.servers.delete(s.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.tcp.servers.watch(s.key).getCached()).name).toBe(s.name);
    });
  });

  describe("dispatch", () => {
    it("should apply the actions to the cached server before the Core replies", async () => {
      const s = await create();
      await client.tcp.servers.retrieve({ key: s.key });
      const sent = client.tcp.servers.dispatch(
        s.key,
        tcp.server.set({ path: ["name"], value: "Pending" }),
      );
      expect(expectLive(client.tcp.servers.watch(s.key).getCached()).name).toBe(
        "Pending",
      );
      await sent;
    });

    it("should roll the cached server back when the Core refuses", async () => {
      const s = await create();
      await client.tcp.servers.retrieve({ key: s.key });
      await expect(
        client.tcp.servers.dispatch(
          s.key,
          tcp.server.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.tcp.servers.watch(s.key).getCached()).name).toBe(s.name);
    });

    it("should refuse an action the cached server cannot hold", async () => {
      const s = await create();
      await client.tcp.servers.retrieve({ key: s.key });
      await expect(
        client.tcp.servers.dispatch(
          s.key,
          tcp.server.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow();
      expect((await client.tcp.servers.retrieve({ key: s.key })).key).toBe(s.key);
    });

    it("should apply the actions and keep the other fields", async () => {
      const s = await create();
      await client.tcp.servers.dispatch(s.key, [
        tcp.server.set({ path: ["name"], value: "Renamed" }),
        tcp.server.set({ path: ["address", "port"], value: 503 }),
      ]);
      const retrieved = await client.tcp.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.address).toEqual({ host: "10.0.0.2", port: 503 });
      expect(retrieved.rack).toBe(rack.key);
    });

    it("should replace the reads and writes that deploys made", async () => {
      const [index, y, cmd] = await client.channels.create([
        { name: `tcp_time_${id.create()}`, dataType: "timestamp", isIndex: true },
        { name: `tcp_y_${id.create()}`, dataType: "float64", virtual: true },
        { name: `tcp_cmd_${id.create()}`, dataType: "float64", virtual: true },
      ]);
      const s = await create();
      const reads = { "a#m": { index: index.key, channels: { "/y": y.key } } };
      const writes = { "t#f": { channel: cmd.key } };
      await client.tcp.servers.retrieve({ key: s.key });
      const sent = client.tcp.servers.dispatch(s.key, [
        tcp.server.set({ path: ["reads"], value: reads }),
        tcp.server.set({ path: ["writes"], value: writes }),
      ]);
      expect(expectLive(client.tcp.servers.watch(s.key).getCached())).toMatchObject({
        reads,
        writes,
      });
      await sent;
      await expect
        .poll(async () => await other.tcp.servers.retrieve({ key: s.key }))
        .toMatchObject({ reads, writes });
    });

    it("should refuse a read whose channel is not a channel key", async () => {
      const s = await create();
      await client.tcp.servers.retrieve({ key: s.key });
      await expect(
        client.tcp.servers.dispatch(
          s.key,
          tcp.server.set({
            path: ["reads"],
            value: { "a#m": { index: 3, channels: { "/y": "x" } } },
          }),
        ),
      ).rejects.toThrow();
      expect(expectLive(client.tcp.servers.watch(s.key).getCached()).reads).toEqual({});
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.tcp.servers.dispatch(
          uuid.create(),
          tcp.server.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the server", async () => {
      const s = await create();
      await client.tcp.servers.delete(s.key);
      await expect(client.tcp.servers.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a server another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.tcp.servers.onSet((server) => seen.push(server.key));
      const s = await create();
      await expect.poll(() => seen).toContain(s.key);
      stop();
    });

    it("should receive a server another client renames", async () => {
      const s = await create();
      await other.tcp.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.tcp.servers.onSet((server) => seen.push(server.name));
      await client.tcp.servers.dispatch(
        s.key,
        tcp.server.set({ path: ["name"], value: "Streamed" }),
      );
      await expect.poll(() => seen).toContain("Streamed");
      stop();
    });

    it("should drop a server another client deletes", async () => {
      const s = await create();
      await other.tcp.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.tcp.servers.onDelete((key) => deleted.push(key));
      await client.tcp.servers.delete(s.key);
      await expect.poll(() => deleted).toContain(s.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a server in a subscribed search", async () => {
      const token = `tcp${Math.random().toString(36).slice(2)}`;
      const s = await create(token);
      const params = { searchTerm: token, types: ["tcp_server" as const] };
      expect(await client.resources.search(params)).toHaveLength(1);
      const list = client.resources.watch(params);
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.tcp.servers.dispatch(
        s.key,
        tcp.server.set({ path: ["name"], value: `${token} renamed` }),
      );
      const key = resource.idToString(tcp.server.resourceID(s.key));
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
      const id = tcp.server.resourceID(key);
      await client.batch.send(
        client.groups.moveRequests([id], group.resourceID(g.key)),
      );
      expect((await client.tcp.servers.retrieve({ key })).group).toEqual(g.key);
      const grouped = await client.tcp.servers.retrieve({ where: { groups: [g.key] } });
      expect(grouped.map((r) => r.key)).toEqual([key]);
      const loose = await client.tcp.servers.retrieve({
        where: { rack: { eq: rack.key }, grouped: false },
      });
      expect(loose.map((r) => r.key)).not.toContain(key);
      await client.batch.send(client.groups.moveRequests([id], rackID));
      expect((await client.tcp.servers.retrieve({ key })).group).toBeUndefined();
    });
  });
});
