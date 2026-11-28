// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { NotFoundError, ValidationError } from "@/index";
import { opcua } from "@/opcua";
import { query } from "@/query";
import { resource } from "@/resource";
import { createTestClient, expectLive, waitForStreamLive } from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const ENDPOINT = "opc.tcp://localhost:4840";

describe("OPC UA server", async () => {
  await other.connect();
  const rack = await client.racks.create({ name: "opcua-server-test" });
  const create = async (name = "PLC"): Promise<opcua.server.Server> =>
    await client.opcua.servers.create({
      rack: rack.key,
      name,
      connection: { endpoint: ENDPOINT },
    });
  const bindRead = async (s: opcua.server.Server): Promise<opcua.server.Read[]> => {
    const index = await client.channels.create({
      name: `opcua_time_${id.create()}`,
      dataType: DataType.TIMESTAMP,
      isIndex: true,
    });
    const data = await client.channels.create({
      name: `opcua_temp_${id.create()}`,
      dataType: DataType.FLOAT64,
      index: index.key,
    });
    const reads = [{ node: "i=2258", field: "", index: index.key, channel: data.key }];
    await client.opcua.servers.update(s.key, {
      group: "configuration",
      reads,
      writes: [],
    });
    return reads;
  };
  const rename = (s: opcua.server.Server, name: string): opcua.server.Update => ({
    group: "identity",
    rack: s.rack,
    name,
    connection: s.connection,
  });

  describe("create", () => {
    it("should store the server with the connection defaults", async () => {
      const s = await create();
      expect(s.connection.auth).toEqual({ type: "anonymous" });
      expect(s.connection.security).toEqual({ mode: "none" });
      const retrieved = await client.opcua.servers.retrieve({ key: s.key });
      expect(retrieved).toEqual(s);
    });

    it("should create several servers", async () => {
      const servers = await client.opcua.servers.create([
        { rack: rack.key, name: "A", connection: { endpoint: ENDPOINT } },
        { rack: rack.key, name: "B", connection: { endpoint: ENDPOINT } },
      ]);
      expect(servers.map((s) => s.name)).toEqual(["A", "B"]);
    });

    it("should throw a ValidationError for an endpoint without opc.tcp", async () => {
      await expect(
        client.opcua.servers.create({
          rack: rack.key,
          name: "Bad",
          connection: { endpoint: "http://localhost:4840" },
        }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
    it("should refuse a server whose key exists", async () => {
      const s = await create();
      const created = client.opcua.servers.create({ ...s, name: "Replaced" });
      await expect(created).rejects.toThrow(ValidationError);
      await expect(created).rejects.toThrow("already exists");
      const retrieved = await client.opcua.servers.retrieve({ key: s.key });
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
        client.opcua.servers.create(
          {
            key,
            rack: rack.key,
            name: "Optimistic",
            connection: { endpoint: ENDPOINT },
          },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.opcua.servers.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the previous server when a create fails", async () => {
      const s = await create();
      await expect(
        client.opcua.servers.create(
          { ...s, name: "Replacement" },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.opcua.servers.watch(s.key).getCached()).name).toBe(
        s.name,
      );
    });

    it("should restore the server when a delete fails", async () => {
      const s = await create();
      await expect(
        client.opcua.servers.delete(s.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect((await client.opcua.servers.retrieve({ key: s.key })).name).toBe(s.name);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the server", async () => {
      const s = await create();
      const retrieved = await client.opcua.servers.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(opcua.server.resourceID(s.key));
      expect(retrieved.status?.details.server).toBe(s.key);
    });

    it("should update the status of a cached server", async () => {
      const s = await create();
      const params = { key: s.key, includeStatus: true };
      onTestFinished(client.opcua.servers.watch(params).onChange(() => {}));
      await client.opcua.servers.retrieve(params);
      await client.statuses.set({
        owner: opcua.server.resourceID(s.key),
        name: s.name,
        variant: "success",
        message: "Server connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, server: s.key, connected: true },
      });
      await expect
        .poll(() => {
          const cached = client.opcua.servers.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Server connected");
    });

    it("should filter servers by rack", async () => {
      const s = await create();
      const servers = await client.opcua.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ key }) => key)).toContain(s.key);
    });

    it("should include the statuses of a filtered list", async () => {
      const s = await create();
      const servers = await client.opcua.servers.retrieve({
        rack: rack.key,
        includeStatus: true,
      });
      const listed = servers.find(({ key }) => key === s.key);
      expect(listed?.status?.owner).toEqual(opcua.server.resourceID(s.key));
    });

    it("should update the status of a server in a watched list", async () => {
      const s = await create();
      const list = client.opcua.servers.watch({ rack: rack.key, includeStatus: true });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.statuses.set({
        owner: opcua.server.resourceID(s.key),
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

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.opcua.servers.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("order", () => {
    const createNamed = async (
      r: number,
      names: string[],
    ): Promise<opcua.server.Server[]> =>
      await client.opcua.servers.create(
        names.map((name) => ({
          rack: r,
          name,
          connection: { endpoint: ENDPOINT },
        })),
      );

    it("should retrieve servers by name, ignoring case", async () => {
      const r = await client.racks.create({ name: "opcua-order" });
      await createNamed(r.key, ["beta", "Alpha", "gamma"]);
      const servers = await client.opcua.servers.retrieve({
        rack: r.key,
        order: { field: "name" },
      });
      expect(servers.map(({ name }) => name)).toEqual(["Alpha", "beta", "gamma"]);
    });

    it("should place a created server in a watched list by name", async () => {
      const r = await client.racks.create({ name: "opcua-order-watch" });
      await createNamed(r.key, ["alpha", "Gamma"]);
      const list = client.opcua.servers.watch({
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

  describe("update", () => {
    it("should write the identity group and keep the bindings", async () => {
      const s = await create();
      const reads = await bindRead(s);
      const stored = await client.opcua.servers.update(s.key, rename(s, "Renamed"));
      const retrieved = await client.opcua.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.reads).toEqual(reads);
      expect(stored).toEqual(retrieved);
    });

    it("should write the configuration group and keep the identity", async () => {
      const s = await create();
      const index = await client.channels.create({
        name: `opcua_time_${id.create()}`,
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      const data = await client.channels.create({
        name: `opcua_temp_${id.create()}`,
        dataType: DataType.FLOAT64,
        index: index.key,
      });
      const reads = [
        { node: "i=2258", field: "", index: index.key, channel: data.key },
      ];
      const stored = await client.opcua.servers.update(s.key, {
        group: "configuration",
        reads,
        writes: [],
      });
      const retrieved = await client.opcua.servers.retrieve({ key: s.key });
      expect(retrieved.reads).toEqual(reads);
      expect(retrieved.name).toBe(s.name);
      expect(stored).toEqual(retrieved);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      const s = await create();
      await expect(
        client.opcua.servers.update(uuid.create(), rename(s, "Missing")),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("dispatch", () => {
    it("should keep edits to different fields from separate dispatches", async () => {
      const s = await create();
      await client.opcua.servers.dispatch(
        s.key,
        opcua.server.set({ path: ["name"], value: "Renamed" }),
      );
      await client.opcua.servers.dispatch(
        s.key,
        opcua.server.set({
          path: ["connection", "endpoint"],
          value: "opc.tcp://other:4840",
        }),
      );
      const retrieved = await client.opcua.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.connection.endpoint).toBe("opc.tcp://other:4840");
      expect(retrieved.rack).toBe(s.rack);
    });

    it("should park a binding whose namespace is an index", async () => {
      const s = await create();
      const ch = await client.channels.create({
        name: `opcua_valve_${id.create()}`,
        dataType: DataType.UINT8,
        virtual: true,
      });
      const unresolved = [{ kind: "write", node: "ns=2;s=Valve", channel: ch.key }];
      await client.opcua.servers.dispatch(
        s.key,
        opcua.server.set({ path: ["unresolved"], value: unresolved }),
      );
      const retrieved = await client.opcua.servers.retrieve({ key: s.key });
      expect(retrieved.unresolved).toEqual(unresolved);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.opcua.servers.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("update", () => {
    it("should write the identity group and keep the bindings", async () => {
      const s = await create();
      const reads = await bindRead(s);
      const stored = await client.opcua.servers.update(s.key, rename(s, "Renamed"));
      const retrieved = await client.opcua.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.reads).toEqual(reads);
      expect(stored).toEqual(retrieved);
    });

    it("should write the configuration group and keep the identity", async () => {
      const s = await create();
      const index = await client.channels.create({
        name: `opcua_time_${id.create()}`,
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      const data = await client.channels.create({
        name: `opcua_temp_${id.create()}`,
        dataType: DataType.FLOAT64,
        index: index.key,
      });
      const reads = [
        { node: "i=2258", field: "", index: index.key, channel: data.key },
      ];
      const stored = await client.opcua.servers.update(s.key, {
        group: "configuration",
        reads,
        writes: [],
      });
      const retrieved = await client.opcua.servers.retrieve({ key: s.key });
      expect(retrieved.reads).toEqual(reads);
      expect(retrieved.name).toBe(s.name);
      expect(stored).toEqual(retrieved);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      const s = await create();
      await expect(
        client.opcua.servers.update(uuid.create(), rename(s, "Missing")),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("dispatch", () => {
    it("should keep edits to different fields from separate dispatches", async () => {
      const s = await create();
      await client.opcua.servers.dispatch(
        s.key,
        opcua.server.set({ path: ["name"], value: "Renamed" }),
      );
      await client.opcua.servers.dispatch(
        s.key,
        opcua.server.set({
          path: ["connection", "endpoint"],
          value: "opc.tcp://other:4840",
        }),
      );
      const retrieved = await client.opcua.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.connection.endpoint).toBe("opc.tcp://other:4840");
      expect(retrieved.rack).toBe(s.rack);
    });

    it("should set the unresolved bindings", async () => {
      const s = await create();
      const unresolved: opcua.server.Unresolved[] = [
        { kind: "write", node: "ns=2;s=Valve", channel: 0 },
      ];
      await client.opcua.servers.dispatch(
        s.key,
        opcua.server.set({ path: ["unresolved"], value: [] }),
      );
      expect((await client.opcua.servers.retrieve({ key: s.key })).unresolved).toEqual(
        [],
      );
      expect(unresolved).toHaveLength(1);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.opcua.servers.dispatch(
          uuid.create(),
          opcua.server.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });

    it("should throw a ValidationError for an invalid value", async () => {
      const s = await create();
      await expect(
        client.opcua.servers.dispatch(
          s.key,
          opcua.server.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should restore the cached server when a dispatch fails", async () => {
      const s = await create();
      await expect(
        client.opcua.servers.dispatch(
          s.key,
          opcua.server.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.opcua.servers.watch(s.key).getCached()).name).toBe(
        s.name,
      );
    });

    it("should throw before sending a set of the key", async () => {
      const s = await create();
      await expect(
        client.opcua.servers.dispatch(s.key, [
          opcua.server.set({ path: ["name"], value: "Unsent" }),
          opcua.server.set({ path: ["key"], value: uuid.create() }),
        ]),
      ).rejects.toThrow('no editable field at "key"');
      expect((await client.opcua.servers.retrieve({ key: s.key })).name).toBe(s.name);
    });
  });

  describe("delete", () => {
    it("should delete the server", async () => {
      const s = await create();
      await client.opcua.servers.delete(s.key);
      await expect(client.opcua.servers.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a server another client updates", async () => {
      const s = await create();
      await other.opcua.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.opcua.servers.onSet((server) => seen.push(server.name));
      await client.opcua.servers.update(s.key, rename(s, "Streamed"));
      await expect.poll(() => seen).toContain("Streamed");
      stop();
    });

    it("should receive a dispatch from another client", async () => {
      const s = await create();
      await other.opcua.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.opcua.servers.onSet((server) => seen.push(server.name));
      await client.opcua.servers.dispatch(
        s.key,
        opcua.server.set({ path: ["name"], value: "Dispatched" }),
      );
      await expect.poll(() => seen).toContain("Dispatched");
      stop();
    });

    it("should cache a server another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.opcua.servers.onSet((server) => seen.push(server.key));
      const s = await create();
      await expect.poll(() => seen).toContain(s.key);
      stop();
    });

    it("should drop a server another client deletes", async () => {
      const s = await create();
      await other.opcua.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.opcua.servers.onDelete((key) => deleted.push(key));
      await client.opcua.servers.delete(s.key);
      await expect.poll(() => deleted).toContain(s.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a server in a subscribed search", async () => {
      const token = `opcua${Math.random().toString(36).slice(2)}`;
      const s = await create(token);
      const params = { searchTerm: token, types: ["opcua_server" as const] };
      expect(await client.resources.search(params)).toHaveLength(1);
      const list = client.resources.watch(params);
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.opcua.servers.update(s.key, rename(s, `${token} renamed`));
      const key = resource.idToString(opcua.server.resourceID(s.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${token} renamed`);
    });
  });
});
