// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import { group } from "@/group";
import { NotFoundError, ValidationError } from "@/index";
import { query } from "@/query";
import { resource } from "@/resource";
import {
  createTestClient,
  expectLive,
  expectProjectMove,
  subscribeSearch,
  waitForStreamLive,
} from "@/testutil";
import { websocket } from "@/websocket";

const client = createTestClient();
const other = createTestClient();

describe("WebSocket server", async () => {
  await other.connect();
  const rack = await client.racks.create({ name: "websocket-server-test" });
  const createNew = (name = uniqueName("Feed")): websocket.server.New => ({
    rack: rack.key,
    name,
    address: { host: "feed.example.com" },
  });
  const create = async (name?: string): Promise<websocket.server.Server> =>
    await client.websocket.servers.create(createNew(name));
  const createSecret = async () =>
    await client.secrets.create({
      name: `websocket_token_${id.create()}`,
      source: "stored",
      value: "token",
    });

  describe("create", () => {
    it("should mint a key and store the server with its defaults", async () => {
      const s = await create();
      expect(s.key).not.toBe("");
      expect(s).toMatchObject({
        transport: { type: "tls", serverTrust: { type: "system_roots" } },
        path: "",
        query: [],
        auth: { type: "none" },
        headers: [],
        maxMessageSize: 16 * 1024 * 1024,
      });
      expect(await client.websocket.servers.retrieve({ key: s.key })).toEqual(s);
    });

    it("should store the URL parts, the login, and the headers", async () => {
      const token = await createSecret();
      const fields: Partial<websocket.server.New> = {
        transport: { type: "plaintext" },
        address: { host: "10.0.0.5", port: 8765 },
        path: "/stream",
        query: [{ parameter: "topic", value: "temps" }],
        auth: { type: "bearer", token: token.key },
        headers: [{ name: "Sec-WebSocket-Protocol", value: "graphql-transport-ws" }],
        maxMessageSize: 65536,
      };
      const s = await client.websocket.servers.create({ ...createNew(), ...fields });
      expect(await client.websocket.servers.retrieve({ key: s.key })).toMatchObject(
        fields,
      );
    });

    it("should create several servers", async () => {
      const [a, b] = [uniqueName("A"), uniqueName("B")];
      const servers = await client.websocket.servers.create([
        createNew(a),
        createNew(b),
      ]);
      expect(servers.map((s) => s.name)).toEqual([a, b]);
    });

    it("should apply a dispatch sent right after the create", async () => {
      const name = uniqueName("Right after");
      const key = uuid.create();
      const created = client.websocket.servers.create(
        { ...createNew(), key },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.websocket.servers.dispatch(
        key,
        websocket.server.set({ path: ["name"], value: name }),
      );
      await created;
      await renamed;
      const retrieved = await client.websocket.servers.retrieve({ key });
      expect(retrieved.name).toBe(name);
    });

    it("should throw a ValidationError for a key that another server holds", async () => {
      const s = await create();
      await expect(
        client.websocket.servers.create({ ...s, name: "Other" }),
      ).rejects.toSatisfy(ValidationError.matches);
      const retrieved = await client.websocket.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe(s.name);
    });

    it("should throw a ValidationError for a missing rack", async () => {
      await expect(
        client.websocket.servers.create({ ...createNew(), rack: 999_999 }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the server", async () => {
      const s = await create();
      const retrieved = await client.websocket.servers.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(websocket.server.resourceID(s.key));
    });

    it("should update the status of a cached server", async () => {
      const s = await create();
      const params = { key: s.key, includeStatus: true };
      onTestFinished(client.websocket.servers.watch(params).onChange(() => {}));
      await client.websocket.servers.retrieve(params);
      await client.statuses.set({
        owner: websocket.server.resourceID(s.key),
        name: s.name,
        variant: "success",
        message: "Connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, server: s.key },
      });
      await expect
        .poll(() => {
          const cached = client.websocket.servers.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Connected");
    });

    it("should filter servers by rack", async () => {
      const s = await create();
      const servers = await client.websocket.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ key }) => key)).toContain(s.key);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.websocket.servers.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("order", () => {
    it("should retrieve servers by name, ignoring case", async () => {
      const r = await client.racks.create({ name: "websocket-order" });
      const base = uniqueName("websocket");
      await client.websocket.servers.create(
        ["beta", "Alpha", "gamma"].map((name): websocket.server.New => ({
          ...createNew(`${base} ${name}`),
          rack: r.key,
        })),
      );
      const servers = await client.websocket.servers.retrieve({
        rack: r.key,
        order: { field: "name" },
      });
      expect(servers.map(({ name }) => name)).toEqual([
        `${base} Alpha`,
        `${base} beta`,
        `${base} gamma`,
      ]);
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
        client.websocket.servers.create(
          { ...createNew(), key },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.websocket.servers.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the server when a delete fails", async () => {
      const s = await create();
      await expect(
        client.websocket.servers.delete(s.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.websocket.servers.watch(s.key).getCached()).name).toBe(
        s.name,
      );
    });
  });

  describe("dispatch", () => {
    it("should set and clear the port of the address in both sessions", async () => {
      const s = await create();
      await other.websocket.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const local = client.websocket.servers.watch(s.key);
      const remote = other.websocket.servers.watch(s.key);
      const setPort = async (port: number | null | undefined): Promise<void> => {
        await client.websocket.servers.dispatch(
          s.key,
          websocket.server.set({ path: ["address", "port"], value: port }),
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
        const live = client.websocket.servers.watch(s.key);
        const sent = client.websocket.servers.dispatch(
          s.key,
          websocket.server.set({ path: ["address", "port"], value: port }),
        );
        expect(expectLive(live.getCached()).address).toEqual(s.address);
        await expect(sent).rejects.toThrow("Failed to parse address");
        expect(expectLive(live.getCached()).address).toEqual(s.address);
      },
    );

    it("should apply the actions to the cached server before the Core replies", async () => {
      const s = await create();
      await client.websocket.servers.retrieve({ key: s.key });
      const sent = client.websocket.servers.dispatch(
        s.key,
        websocket.server.set({ path: ["path"], value: "/pending" }),
      );
      expect(expectLive(client.websocket.servers.watch(s.key).getCached()).path).toBe(
        "/pending",
      );
      await sent;
    });

    it("should roll the cached server back when the Core refuses", async () => {
      const s = await create();
      await client.websocket.servers.retrieve({ key: s.key });
      await expect(
        client.websocket.servers.dispatch(
          s.key,
          websocket.server.set({ path: ["max_message_size"], value: 0 }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(
        expectLive(client.websocket.servers.watch(s.key).getCached()).maxMessageSize,
      ).toBe(s.maxMessageSize);
    });

    it("should refuse an action the cached server cannot hold", async () => {
      const s = await create();
      await client.websocket.servers.retrieve({ key: s.key });
      await expect(
        client.websocket.servers.dispatch(
          s.key,
          websocket.server.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow(`no editable field at "key"`);
      expect((await client.websocket.servers.retrieve({ key: s.key })).key).toBe(s.key);
    });

    it("should set the login, the headers, and the query, and keep the other fields", async () => {
      const token = await createSecret();
      const s = await create();
      const auth = { type: "api_key_header", key: token.key, header: "X-API-Key" };
      const headers = [{ name: "Sec-WebSocket-Protocol", value: "json" }];
      const params = [{ parameter: "topic", value: "pressure" }];
      await client.websocket.servers.dispatch(s.key, [
        websocket.server.set({ path: ["auth"], value: auth }),
        websocket.server.set({ path: ["headers"], value: headers }),
        websocket.server.set({ path: ["query"], value: params }),
        websocket.server.set({ path: ["transport"], value: { type: "plaintext" } }),
        websocket.server.set({ path: ["max_message_size"], value: 4096 }),
      ]);
      const retrieved = await client.websocket.servers.retrieve({ key: s.key });
      expect(retrieved).toMatchObject({
        auth,
        headers,
        query: params,
        transport: { type: "plaintext" },
        maxMessageSize: 4096,
        name: s.name,
        address: s.address,
        rack: rack.key,
      });
    });

    it("should replace the reads and writes that deploys made", async () => {
      const [y, cmd] = await client.channels.create([
        { name: `websocket_y_${id.create()}`, dataType: "float64", virtual: true },
        { name: `websocket_cmd_${id.create()}`, dataType: "float64", virtual: true },
      ]);
      const s = await create();
      const reads = { "a#m": { channels: { "/y": y.key } } };
      const writes = { "t#f": { channel: cmd.key } };
      await client.websocket.servers.dispatch(s.key, [
        websocket.server.set({ path: ["reads"], value: reads }),
        websocket.server.set({ path: ["writes"], value: writes }),
      ]);
      await expect
        .poll(async () => await other.websocket.servers.retrieve({ key: s.key }))
        .toMatchObject({ reads, writes });
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.websocket.servers.dispatch(
          uuid.create(),
          websocket.server.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the server", async () => {
      const s = await create();
      await client.websocket.servers.delete(s.key);
      await expect(client.websocket.servers.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a server another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.websocket.servers.onSet((server) => seen.push(server.key));
      const s = await create();
      await expect.poll(() => seen).toContain(s.key);
      stop();
    });

    it("should drop a server another client deletes", async () => {
      const s = await create();
      await other.websocket.servers.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.websocket.servers.onDelete((key) => deleted.push(key));
      await client.websocket.servers.delete(s.key);
      await expect.poll(() => deleted).toContain(s.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a server in a subscribed search", async () => {
      const token = `ws${Math.random().toString(36).slice(2)}`;
      const s = await create(token);
      const params = { searchTerm: token, types: ["websocket_server" as const] };
      expect(await client.resources.search(params)).toHaveLength(1);
      const list = await subscribeSearch(client, params);
      await client.websocket.servers.dispatch(
        s.key,
        websocket.server.set({ path: ["name"], value: `${token} renamed` }),
      );
      const key = resource.idToString(websocket.server.resourceID(s.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${token} renamed`);
    });
  });

  describe("group", () => {
    it("should move a server into a group of its rack and back out", async () => {
      const rackID = { type: "rack" as const, key: String(rack.key) };
      const g = await client.groups.create({ name: "Feeds", parent: rackID });
      const { key } = await create();
      const id = websocket.server.resourceID(key);
      await client.batch.send(
        client.groups.moveRequests([id], group.resourceID(g.key)),
      );
      expect((await client.websocket.servers.retrieve({ key })).group).toEqual(g.key);
      const grouped = await client.websocket.servers.retrieve({
        where: { groups: [g.key] },
      });
      expect(grouped.map((r) => r.key)).toEqual([key]);
      await client.batch.send(client.groups.moveRequests([id], rackID));
      expect((await client.websocket.servers.retrieve({ key })).group).toBeUndefined();
    });
  });

  describe("project", () => {
    it("should move a server into a project and back out", async () => {
      const { key } = await create();
      await expectProjectMove({ client, records: client.websocket.servers, key });
    });
  });
});
