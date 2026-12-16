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

import { group } from "@/group";
import { http } from "@/http";
import { NotFoundError, ValidationError } from "@/index";
import { query } from "@/query";
import { resource } from "@/resource";
import {
  CERTIFICATE,
  createTestClient,
  describeNameOrder,
  expectLive,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const token = (): string => `h${Math.random().toString(36).slice(2, 12)}`;

describe("HTTP server", async () => {
  await client.connect();
  await other.connect();
  const rack = await client.racks.create({ name: "http-server-test" });
  const create = async (name = "Weather API"): Promise<http.server.Server> =>
    await client.http.servers.create({
      rack: rack.key,
      name,
      address: { host: "weather.example.com" },
    });

  describe("create", () => {
    it("should mint a key and store the server with its defaults", async () => {
      const s = await create();
      expect(s.key).not.toHaveLength(0);
      expect(s.transport).toEqual({
        type: "tls",
        serverTrust: { type: "system_roots" },
      });
      expect(s.auth).toEqual({ type: "none" });
      const retrieved = await client.http.servers.retrieve({ key: s.key });
      expect(retrieved).toEqual(s);
    });

    it("should create several servers", async () => {
      const servers = await client.http.servers.create([
        { rack: rack.key, name: "A", address: { host: "a.example.com" } },
        { rack: rack.key, name: "B", address: { host: "b.example.com" } },
      ]);
      expect(servers.map(({ name }) => name)).toEqual(["A", "B"]);
    });

    it("should throw a ValidationError for a key that another server holds", async () => {
      const s = await create();
      await expect(
        client.http.servers.create({ ...s, name: "Other" }),
      ).rejects.toSatisfy(ValidationError.matches);
      const retrieved = await client.http.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe(s.name);
    });

    it("should throw a ValidationError for a server on a missing rack", async () => {
      await expect(
        client.http.servers.create({
          rack: 999_999,
          name: "Orphan",
          address: { host: "weather.example.com" },
        }),
      ).rejects.toSatisfy(ValidationError.matches);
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
        client.http.servers.create(
          {
            key,
            rack: rack.key,
            name: "Optimistic",
            address: { host: "o.example.com" },
          },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.http.servers.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the server when a delete fails", async () => {
      const s = await create();
      await expect(
        client.http.servers.delete(s.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.http.servers.watch(s.key).getCached()).name).toBe(
        s.name,
      );
    });
  });

  describe("retrieve", () => {
    it("should include the status of the server", async () => {
      const s = await create();
      const retrieved = await client.http.servers.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(http.server.resourceID(s.key));
      expect(retrieved.status?.details.server).toBe(s.key);
    });

    it("should update the status of a cached server", async () => {
      const s = await create();
      const params = { key: s.key, includeStatus: true };
      onTestFinished(client.http.servers.watch(params).onChange(() => {}));
      await client.http.servers.retrieve(params);
      await client.statuses.set({
        owner: http.server.resourceID(s.key),
        name: s.name,
        variant: "success",
        message: "Server reachable",
        time: TimeStamp.now(),
        details: { rack: rack.key, server: s.key },
      });
      await expect
        .poll(() => {
          const cached = client.http.servers.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Server reachable");
    });

    it("should filter servers by rack", async () => {
      const s = await create();
      const servers = await client.http.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ key }) => key)).toContain(s.key);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.http.servers.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describeNameOrder(client, client.http.servers, {
    prefix: "http",
    createNew: (rack, name): http.server.New => ({
      rack,
      name,
      address: { host: "order.example.com" },
    }),
  });

  describe("dispatch", () => {
    it("should set and clear the port of the address in both sessions", async () => {
      const s = await create();
      await other.http.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const local = client.http.servers.watch(s.key);
      const remote = other.http.servers.watch(s.key);
      const setPort = async (port: number | null | undefined): Promise<void> => {
        await client.http.servers.dispatch(
          s.key,
          http.server.set({ path: ["address", "port"], value: port }),
        );
        const expected = { host: s.address.host, port: port ?? undefined };
        expect(expectLive(local.getCached()).address).toEqual(expected);
        await expect
          .poll(() => expectLive(remote.getCached()).address)
          .toEqual(expected);
      };
      await setPort(8443);
      await setPort(undefined);
      await setPort(9443);
      await setPort(null);
    });

    it.each([0, 65536])(
      "should refuse a port of %d and keep the cached address",
      async (port) => {
        const s = await create();
        const live = client.http.servers.watch(s.key);
        const sent = client.http.servers.dispatch(
          s.key,
          http.server.set({ path: ["address", "port"], value: port }),
        );
        expect(expectLive(live.getCached()).address).toEqual(s.address);
        await expect(sent).rejects.toThrow("Failed to parse address");
        expect(expectLive(live.getCached()).address).toEqual(s.address);
      },
    );

    it("should set and clear the client certificate in both sessions", async () => {
      const s = await create();
      const certificate = await client.certificates.create({
        name: "Client",
        source: "stored",
        ...CERTIFICATE,
      });
      await other.http.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const local = client.http.servers.watch(s.key);
      const remote = other.http.servers.watch(s.key);
      const setCertificate = async (
        value: string | null | undefined,
      ): Promise<void> => {
        await client.http.servers.dispatch(
          s.key,
          http.server.set({ path: ["transport", "client_certificate"], value }),
        );
        const expected = {
          type: "tls",
          serverTrust: { type: "system_roots" },
          clientCertificate: value ?? undefined,
        };
        expect(expectLive(local.getCached()).transport).toEqual(expected);
        await expect
          .poll(() => expectLive(remote.getCached()).transport)
          .toEqual(expected);
      };
      await setCertificate(certificate.key);
      await setCertificate(undefined);
      await setCertificate(certificate.key);
      await setCertificate(null);
    });

    it("should keep edits to different fields from separate dispatches", async () => {
      const s = await create();
      await client.http.servers.dispatch(
        s.key,
        http.server.set({ path: ["name"], value: "Renamed" }),
      );
      await client.http.servers.dispatch(
        s.key,
        http.server.set({ path: ["base_path"], value: "/v2" }),
      );
      const retrieved = await client.http.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.basePath).toBe("/v2");
      expect(retrieved.address).toEqual(s.address);
    });

    it("should insert a write into the server by its key", async () => {
      const s = await create();
      const index = await client.channels.create({
        name: `http_time_${id.create()}`,
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      const cmd = await client.channels.create({
        name: `http_valve_${id.create()}`,
        dataType: DataType.FLOAT64,
        index: index.key,
      });
      const write = {
        key: "valve",
        request: { method: "POST", path: "/valve", query: [] },
        channel: cmd.key,
      };
      await client.http.servers.dispatch(
        s.key,
        http.server.insert({ path: ["writes"], value: write }),
      );
      expect((await client.http.servers.retrieve({ key: s.key })).writes).toEqual([
        write,
      ]);
    });

    it("should keep the case of request paths and pointers", async () => {
      const s = await create();
      const index = await client.channels.create({
        name: `http_time_${id.create()}`,
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      const createRead = async (path: string, pointer: string) => ({
        key: id.create(),
        request: { method: "GET", path, query: [] },
        pointer,
        index: index.key,
        channel: (
          await client.channels.create({
            name: `http_sensor_${id.create()}`,
            dataType: DataType.FLOAT64,
            index: index.key,
          })
        ).key,
      });
      const reads = [
        await createRead("/api/sensorData", "/sensorData/maxTemp"),
        await createRead("/api/sensor_data", "/sensor_data/max_temp"),
      ];
      await client.http.servers.dispatch(
        s.key,
        http.server.set({ path: ["reads"], value: reads }),
      );
      const cached = expectLive(client.http.servers.watch(s.key).getCached());
      expect(cached.reads).toEqual(reads);
      await expect
        .poll(async () => (await other.http.servers.retrieve({ key: s.key })).reads)
        .toEqual(reads);
    });

    it("should cache the request path that the Core normalizes", async () => {
      const s = await create();
      const index = await client.channels.create({
        name: `http_time_${id.create()}`,
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      const cmd = await client.channels.create({
        name: `http_pump_${id.create()}`,
        dataType: DataType.FLOAT64,
        index: index.key,
      });
      await client.http.servers.dispatch(
        s.key,
        http.server.insert({
          path: ["writes"],
          value: {
            key: "pump",
            request: { method: "POST", path: "pump", query: [] },
            channel: cmd.key,
          },
        }),
      );
      const cached = expectLive(client.http.servers.watch(s.key).getCached());
      expect(cached.writes[0].request.path).toBe("/pump");
    });

    it("should set a timeout in the string form that the Core stores", async () => {
      const s = await create();
      await client.http.servers.dispatch(
        s.key,
        http.server.set({ path: ["timeout"], value: "2000000000" }),
      );
      const retrieved = await client.http.servers.retrieve({ key: s.key });
      expect(retrieved.timeout).toBe(2000000000);
    });

    it("should deliver a dispatch to another client's cache", async () => {
      const s = await create();
      await other.http.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      await client.http.servers.dispatch(
        s.key,
        http.server.set({ path: ["name"], value: "Remote" }),
      );
      await expect
        .poll(async () => (await other.http.servers.retrieve({ key: s.key })).name)
        .toBe("Remote");
    });

    it("should throw a ValidationError for an invalid result", async () => {
      const s = await create();
      await expect(
        client.http.servers.dispatch(
          s.key,
          http.server.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.http.servers.dispatch(
          uuid.create(),
          http.server.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the server", async () => {
      const s = await create();
      await client.http.servers.delete(s.key);
      await expect(client.http.servers.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a server another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.http.servers.onSet((s) => seen.push(s.key));
      const s = await create();
      await expect.poll(() => seen).toContain(s.key);
      stop();
    });

    it("should drop a server another client deletes", async () => {
      const s = await create();
      await other.http.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.http.servers.onDelete((key) => deleted.push(key));
      await client.http.servers.delete(s.key);
      await expect.poll(() => deleted).toContain(s.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a server in a subscribed search", async () => {
      const name = token();
      const s = await create(name);
      const types: resource.Type[] = ["http_server"];
      const list = client.resources.watch({ searchTerm: name, types });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.http.servers.dispatch(
        s.key,
        http.server.set({ path: ["name"], value: `${name} renamed` }),
      );
      const key = resource.idToString(http.server.resourceID(s.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${name} renamed`);
    });
  });

  describe("group", () => {
    it("should move a server into a group of its rack and back out", async () => {
      const rackID = { type: "rack" as const, key: String(rack.key) };
      const g = await client.groups.create({ name: "Pumps", parent: rackID });
      const { key } = await create();
      const id = http.server.resourceID(key);
      await client.batch.send(
        client.groups.moveRequests([id], group.resourceID(g.key)),
      );
      expect((await client.http.servers.retrieve({ key })).group).toEqual(g.key);
      const grouped = await client.http.servers.retrieve({
        where: { groups: [g.key] },
      });
      expect(grouped.map((r) => r.key)).toEqual([key]);
      const loose = await client.http.servers.retrieve({
        where: { rack: { eq: rack.key }, grouped: false },
      });
      expect(loose.map((r) => r.key)).not.toContain(key);
      await client.batch.send(client.groups.moveRequests([id], rackID));
      expect((await client.http.servers.retrieve({ key })).group).toBeUndefined();
    });
  });
});
