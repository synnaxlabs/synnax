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
import { createTestClient, expectLive, waitForStreamLive } from "@/testutil";
import { udp } from "@/udp";

const client = createTestClient();
const other = createTestClient();

/** The endpoints of every socket the spec creates. */
const createEndpoints = (): Pick<udp.socket.New, "local" | "remote"> => ({
  local: { host: "0.0.0.0", port: 5000 },
  remote: { host: "10.0.0.2", port: 5001 },
});

describe("UDP socket", async () => {
  await other.connect();
  const rack = await client.racks.create({ name: "udp-socket-test" });
  const createNew = (name = "Telemetry"): udp.socket.New => ({
    rack: rack.key,
    name,
    ...createEndpoints(),
  });
  const create = async (name?: string): Promise<udp.socket.Socket> =>
    await client.udp.sockets.create(createNew(name));

  describe("create", () => {
    it("should mint a key and store the socket", async () => {
      const s = await create();
      expect(s.key).not.toBe("");
      expect(await client.udp.sockets.retrieve({ key: s.key })).toEqual(s);
    });

    it("should keep the channels that deploys made", async () => {
      const [index, lat, cmd] = await client.channels.create([
        { name: `udp_time_${id.create()}`, dataType: "timestamp", isIndex: true },
        { name: `udp_lat_${id.create()}`, dataType: "float64", virtual: true },
        { name: `udp_cmd_${id.create()}`, dataType: "float64", virtual: true },
      ]);
      const s = await client.udp.sockets.create({
        ...createNew(),
        reads: { "entry#message": { index: index.key, channels: { "/lat": lat.key } } },
        writes: { "target#cmd": { channel: cmd.key } },
      });
      const retrieved = await client.udp.sockets.retrieve({ key: s.key });
      expect(retrieved.reads).toEqual({
        "entry#message": { index: index.key, channels: { "/lat": lat.key } },
      });
      expect(retrieved.writes).toEqual({ "target#cmd": { channel: cmd.key } });
    });

    it("should set the reads and writes of a socket", async () => {
      const [index, lat, cmd] = await client.channels.create([
        { name: `udp_time_${id.create()}`, dataType: "timestamp", isIndex: true },
        { name: `udp_lat_${id.create()}`, dataType: "float64", virtual: true },
        { name: `udp_cmd_${id.create()}`, dataType: "float64", virtual: true },
      ]);
      const s = await create();
      const reads = {
        "entry_1#message": { index: index.key, channels: { "/lat_deg": lat.key } },
      };
      const writes = { "target_1#cmd_value": { channel: cmd.key } };
      await client.udp.sockets.dispatch(s.key, [
        udp.socket.set({ path: ["reads"], value: reads }),
        udp.socket.set({ path: ["writes"], value: writes }),
      ]);
      const cached = await client.udp.sockets.retrieve({ key: s.key });
      expect(cached.reads).toEqual(reads);
      expect(cached.writes).toEqual(writes);
      const stored = await createTestClient().udp.sockets.retrieve({ key: s.key });
      expect(stored.reads).toEqual(reads);
      expect(stored.writes).toEqual(writes);
    });

    it("should create several sockets", async () => {
      const sockets = await client.udp.sockets.create([createNew("A"), createNew("B")]);
      expect(sockets.map((s) => s.name)).toEqual(["A", "B"]);
    });

    it("should apply a dispatch sent right after the create", async () => {
      const key = uuid.create();
      const created = client.udp.sockets.create(
        { ...createNew(), key },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.udp.sockets.dispatch(
        key,
        udp.socket.set({ path: ["name"], value: "Right after" }),
      );
      await created;
      await renamed;
      const retrieved = await client.udp.sockets.retrieve({ key });
      expect(retrieved.name).toBe("Right after");
    });

    it("should throw a ValidationError for a key that another socket holds", async () => {
      const s = await create();
      await expect(
        client.udp.sockets.create({ ...s, name: "Other" }),
      ).rejects.toSatisfy(ValidationError.matches);
      const retrieved = await client.udp.sockets.retrieve({ key: s.key });
      expect(retrieved.name).toBe(s.name);
    });

    it("should throw a ValidationError for a missing rack", async () => {
      await expect(
        client.udp.sockets.create({ ...createNew(), rack: 999_999 }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the socket", async () => {
      const s = await create();
      const retrieved = await client.udp.sockets.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(udp.socket.resourceID(s.key));
    });

    it("should update the status of a cached socket", async () => {
      const s = await create();
      const params = { key: s.key, includeStatus: true };
      onTestFinished(client.udp.sockets.watch(params).onChange(() => {}));
      await client.udp.sockets.retrieve(params);
      await client.statuses.set({
        owner: udp.socket.resourceID(s.key),
        name: s.name,
        variant: "success",
        message: "Connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, socket: s.key },
      });
      await expect
        .poll(() => {
          const cached = client.udp.sockets.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Connected");
    });

    it("should update the status of a socket in a watched list", async () => {
      const s = await create();
      const list = client.udp.sockets.watch({ rack: rack.key, includeStatus: true });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.statuses.set({
        owner: udp.socket.resourceID(s.key),
        name: s.name,
        variant: "warning",
        message: "Degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, socket: s.key },
      });
      await expect
        .poll(
          () =>
            list.getCached()?.records.find(({ key }) => key === s.key)?.status?.message,
        )
        .toBe("Degraded");
    });

    it("should filter sockets by rack", async () => {
      const s = await create();
      const sockets = await client.udp.sockets.retrieve({ rack: rack.key });
      expect(sockets.map(({ key }) => key)).toContain(s.key);
    });

    it("should throw a NotFoundError for a missing socket", async () => {
      await expect(client.udp.sockets.retrieve({ key: uuid.create() })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic socket when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.udp.sockets.create({ ...createNew(), key }, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.udp.sockets.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the socket when a delete fails", async () => {
      const s = await create();
      await expect(
        client.udp.sockets.delete(s.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.udp.sockets.watch(s.key).getCached()).name).toBe(s.name);
    });
  });

  describe("dispatch", () => {
    it("should apply the actions to the cached socket before the Core replies", async () => {
      const s = await create();
      await client.udp.sockets.retrieve({ key: s.key });
      const sent = client.udp.sockets.dispatch(
        s.key,
        udp.socket.set({ path: ["name"], value: "Pending" }),
      );
      expect(expectLive(client.udp.sockets.watch(s.key).getCached()).name).toBe(
        "Pending",
      );
      await sent;
    });

    it("should roll the cached socket back when the Core refuses", async () => {
      const s = await create();
      await client.udp.sockets.retrieve({ key: s.key });
      await expect(
        client.udp.sockets.dispatch(
          s.key,
          udp.socket.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.udp.sockets.watch(s.key).getCached()).name).toBe(s.name);
    });

    it("should refuse an action the cached socket cannot hold", async () => {
      const s = await create();
      await client.udp.sockets.retrieve({ key: s.key });
      await expect(
        client.udp.sockets.dispatch(
          s.key,
          udp.socket.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow();
      expect((await client.udp.sockets.retrieve({ key: s.key })).key).toBe(s.key);
    });

    it("should apply the actions and keep the other fields", async () => {
      const s = await create();
      await client.udp.sockets.dispatch(
        s.key,
        udp.socket.set({ path: ["name"], value: "Renamed" }),
      );
      const retrieved = await client.udp.sockets.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved).toMatchObject(createEndpoints());
    });

    it("should set the local and remote ports", async () => {
      const s = await create();
      await client.udp.sockets.dispatch(s.key, [
        udp.socket.set({ path: ["local", "port"], value: 6000 }),
        udp.socket.set({ path: ["remote", "port"], value: 6001 }),
      ]);
      const retrieved = await client.udp.sockets.retrieve({ key: s.key });
      expect(retrieved.local).toEqual({ host: "0.0.0.0", port: 6000 });
      expect(retrieved.remote).toEqual({ host: "10.0.0.2", port: 6001 });
    });

    it("should set and clear the remote endpoint in both sessions", async () => {
      const s = await create();
      await other.udp.sockets.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const local = client.udp.sockets.watch(s.key);
      const remote = other.udp.sockets.watch(s.key);
      const setRemote = async (
        value: udp.socket.Socket["remote"] | null,
      ): Promise<void> => {
        await client.udp.sockets.dispatch(
          s.key,
          udp.socket.set({ path: ["remote"], value }),
        );
        const expected = value ?? undefined;
        expect(expectLive(local.getCached()).remote).toEqual(expected);
        await expect
          .poll(() => expectLive(remote.getCached()).remote)
          .toEqual(expected);
      };
      await setRemote(undefined);
      await setRemote(s.remote);
      await setRemote(null);
    });

    it("should set and clear the local host and port in both sessions", async () => {
      const s = await create();
      await other.udp.sockets.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const local = client.udp.sockets.watch(s.key);
      const remote = other.udp.sockets.watch(s.key);
      const setLocal = async (
        field: "host" | "port",
        value: string | number | null | undefined,
      ): Promise<void> => {
        const before = expectLive(local.getCached()).local;
        await client.udp.sockets.dispatch(
          s.key,
          udp.socket.set({ path: ["local", field], value }),
        );
        const expected = { ...before, [field]: value ?? undefined };
        expect(expectLive(local.getCached()).local).toEqual(expected);
        await expect.poll(() => expectLive(remote.getCached()).local).toEqual(expected);
      };
      await setLocal("host", undefined);
      await setLocal("host", "127.0.0.1");
      await setLocal("host", null);
      await setLocal("port", undefined);
      await setLocal("port", 6000);
      await setLocal("port", null);
    });

    it("should remove the remote endpoint", async () => {
      const s = await create();
      await client.udp.sockets.dispatch(
        s.key,
        udp.socket.remove({ path: [], key: "remote" }),
      );
      const retrieved = await client.udp.sockets.retrieve({ key: s.key });
      expect(retrieved.remote).toBeUndefined();
      expect(retrieved.local).toEqual({ host: "0.0.0.0", port: 5000 });
    });

    it("should throw a NotFoundError for a missing socket", async () => {
      await expect(
        client.udp.sockets.dispatch(
          uuid.create(),
          udp.socket.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the socket", async () => {
      const s = await create();
      await client.udp.sockets.delete(s.key);
      await expect(client.udp.sockets.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a socket another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.udp.sockets.onSet((socket) => seen.push(socket.key));
      const s = await create();
      await expect.poll(() => seen).toContain(s.key);
      stop();
    });

    it("should receive a socket another client renames", async () => {
      const s = await create();
      await other.udp.sockets.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.udp.sockets.onSet((socket) => seen.push(socket.name));
      await client.udp.sockets.dispatch(
        s.key,
        udp.socket.set({ path: ["name"], value: "Streamed" }),
      );
      await expect.poll(() => seen).toContain("Streamed");
      stop();
    });

    it("should drop a socket another client deletes", async () => {
      const s = await create();
      await other.udp.sockets.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.udp.sockets.onDelete((key) => deleted.push(key));
      await client.udp.sockets.delete(s.key);
      await expect.poll(() => deleted).toContain(s.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a socket in a subscribed search", async () => {
      const token = `udp${Math.random().toString(36).slice(2)}`;
      const s = await create(token);
      const params = { searchTerm: token, types: ["udp_socket" as const] };
      expect(await client.resources.search(params)).toHaveLength(1);
      const list = client.resources.watch(params);
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.udp.sockets.dispatch(
        s.key,
        udp.socket.set({ path: ["name"], value: `${token} renamed` }),
      );
      const key = resource.idToString(udp.socket.resourceID(s.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${token} renamed`);
    });
  });

  describe("group", () => {
    it("should move a socket into a group of its rack and back out", async () => {
      const rackID = { type: "rack" as const, key: String(rack.key) };
      const g = await client.groups.create({ name: "Pumps", parent: rackID });
      const { key } = await create();
      const id = udp.socket.resourceID(key);
      await client.batch.send(
        client.groups.moveRequests([id], group.resourceID(g.key)),
      );
      expect((await client.udp.sockets.retrieve({ key })).group).toEqual(g.key);
      const grouped = await client.udp.sockets.retrieve({ where: { groups: [g.key] } });
      expect(grouped.map((r) => r.key)).toEqual([key]);
      const loose = await client.udp.sockets.retrieve({
        where: { rack: { eq: rack.key }, grouped: false },
      });
      expect(loose.map((r) => r.key)).not.toContain(key);
      await client.batch.send(client.groups.moveRequests([id], rackID));
      expect((await client.udp.sockets.retrieve({ key })).group).toBeUndefined();
    });
  });
});
