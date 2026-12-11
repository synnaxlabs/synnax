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
import { serial } from "@/serial";
import { createTestClient, expectLive, waitForStreamLive } from "@/testutil";

const client = createTestClient();
const other = createTestClient();

describe("Serial port", async () => {
  await other.connect();
  const rack = await client.racks.create({ name: "serial-port-test" });
  const createNew = (name = "Scale"): serial.port.New => ({
    rack: rack.key,
    name,
    path: "/dev/ttyUSB0",
    line: { baudRate: 9600 },
  });
  const create = async (name?: string): Promise<serial.port.Port> =>
    await client.serial.ports.create(createNew(name));

  describe("create", () => {
    it("should mint a key and store the port", async () => {
      const s = await create();
      expect(s.key).not.toBe("");
      expect(await client.serial.ports.retrieve({ key: s.key })).toEqual(s);
    });

    it("should keep the channels that deploys made", async () => {
      const [index, lat, cmd] = await client.channels.create([
        { name: id.create(), dataType: "timestamp", isIndex: true },
        { name: id.create(), dataType: "float64", virtual: true },
        { name: id.create(), dataType: "float64", virtual: true },
      ]);
      const s = await client.serial.ports.create({
        ...createNew(),
        reads: { "entry#message": { index: index.key, channels: { "/lat": lat.key } } },
        writes: { "target#cmd": { channel: cmd.key } },
      });
      const retrieved = await client.serial.ports.retrieve({ key: s.key });
      expect(retrieved.reads).toEqual({
        "entry#message": { index: index.key, channels: { "/lat": lat.key } },
      });
      expect(retrieved.writes).toEqual({ "target#cmd": { channel: cmd.key } });
    });

    it("should set the reads and writes of a port", async () => {
      const [index, lat, cmd] = await client.channels.create([
        { name: `serial_time_${id.create()}`, dataType: "timestamp", isIndex: true },
        { name: `serial_lat_${id.create()}`, dataType: "float64", virtual: true },
        { name: `serial_cmd_${id.create()}`, dataType: "float64", virtual: true },
      ]);
      const p = await create();
      const reads = {
        "entry#message": { index: index.key, channels: { "/lat_deg": lat.key } },
      };
      const writes = { "target#cmd_v": { channel: cmd.key } };
      await client.serial.ports.dispatch(p.key, [
        serial.port.set({ path: ["reads"], value: reads }),
        serial.port.set({ path: ["writes"], value: writes }),
      ]);
      const retrieved = await client.serial.ports.retrieve({ key: p.key });
      expect(retrieved.reads).toEqual(reads);
      expect(retrieved.writes).toEqual(writes);
    });

    it("should create several ports", async () => {
      const ports = await client.serial.ports.create([createNew("A"), createNew("B")]);
      expect(ports.map((s) => s.name)).toEqual(["A", "B"]);
    });

    it("should apply a dispatch sent right after the create", async () => {
      const key = uuid.create();
      const created = client.serial.ports.create(
        { ...createNew(), key },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.serial.ports.dispatch(
        key,
        serial.port.set({ path: ["name"], value: "Right after" }),
      );
      await created;
      await renamed;
      const retrieved = await client.serial.ports.retrieve({ key });
      expect(retrieved.name).toBe("Right after");
    });

    it("should throw a ValidationError for a key that another port holds", async () => {
      const s = await create();
      await expect(
        client.serial.ports.create({ ...s, name: "Other" }),
      ).rejects.toSatisfy(ValidationError.matches);
      const retrieved = await client.serial.ports.retrieve({ key: s.key });
      expect(retrieved.name).toBe(s.name);
    });

    it("should throw a ValidationError for a missing rack", async () => {
      await expect(
        client.serial.ports.create({ ...createNew(), rack: 999_999 }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the port", async () => {
      const s = await create();
      const retrieved = await client.serial.ports.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(serial.port.resourceID(s.key));
    });

    it("should update the status of a cached port", async () => {
      const s = await create();
      const params = { key: s.key, includeStatus: true };
      onTestFinished(client.serial.ports.watch(params).onChange(() => {}));
      await client.serial.ports.retrieve(params);
      await client.statuses.set({
        owner: serial.port.resourceID(s.key),
        name: s.name,
        variant: "success",
        message: "Connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, port: s.key },
      });
      await expect
        .poll(() => {
          const cached = client.serial.ports.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Connected");
    });

    it("should update the status of a port in a watched list", async () => {
      const s = await create();
      const list = client.serial.ports.watch({ rack: rack.key, includeStatus: true });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.statuses.set({
        owner: serial.port.resourceID(s.key),
        name: s.name,
        variant: "warning",
        message: "Degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, port: s.key },
      });
      await expect
        .poll(
          () =>
            list.getCached()?.records.find(({ key }) => key === s.key)?.status?.message,
        )
        .toBe("Degraded");
    });

    it("should filter ports by rack", async () => {
      const s = await create();
      const ports = await client.serial.ports.retrieve({ rack: rack.key });
      expect(ports.map(({ key }) => key)).toContain(s.key);
    });

    it("should throw a NotFoundError for a missing port", async () => {
      await expect(
        client.serial.ports.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic port when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.serial.ports.create({ ...createNew(), key }, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.serial.ports.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the port when a delete fails", async () => {
      const s = await create();
      await expect(
        client.serial.ports.delete(s.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.serial.ports.watch(s.key).getCached()).name).toBe(
        s.name,
      );
    });
  });

  describe("order", () => {
    const createNamed = async (
      r: number,
      names: string[],
    ): Promise<serial.port.Port[]> =>
      await client.serial.ports.create(
        names.map((name): serial.port.New => ({ ...createNew(name), rack: r })),
      );

    it("should retrieve ports by name, ignoring case", async () => {
      const r = await client.racks.create({ name: "serial-order" });
      await createNamed(r.key, ["beta", "Alpha", "gamma"]);
      const ports = await client.serial.ports.retrieve({
        rack: r.key,
        order: { field: "name" },
      });
      expect(ports.map(({ name }) => name)).toEqual(["Alpha", "beta", "gamma"]);
    });

    it("should place a created port in a watched list by name", async () => {
      const r = await client.racks.create({ name: "serial-order-watch" });
      await createNamed(r.key, ["alpha", "Gamma"]);
      const list = client.serial.ports.watch({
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
    it("should apply the actions to the cached port before the Core replies", async () => {
      const s = await create();
      await client.serial.ports.retrieve({ key: s.key });
      const sent = client.serial.ports.dispatch(
        s.key,
        serial.port.set({ path: ["name"], value: "Pending" }),
      );
      expect(expectLive(client.serial.ports.watch(s.key).getCached()).name).toBe(
        "Pending",
      );
      await sent;
    });

    it("should roll the cached port back when the Core refuses", async () => {
      const s = await create();
      await client.serial.ports.retrieve({ key: s.key });
      await expect(
        client.serial.ports.dispatch(
          s.key,
          serial.port.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.serial.ports.watch(s.key).getCached()).name).toBe(
        s.name,
      );
    });

    it("should refuse an action the cached port cannot hold", async () => {
      const s = await create();
      await client.serial.ports.retrieve({ key: s.key });
      await expect(
        client.serial.ports.dispatch(
          s.key,
          serial.port.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow();
      expect((await client.serial.ports.retrieve({ key: s.key })).key).toBe(s.key);
    });

    it("should apply the actions and keep the other fields", async () => {
      const s = await create();
      await client.serial.ports.dispatch(s.key, [
        serial.port.set({ path: ["name"], value: "Renamed" }),
        serial.port.set({ path: ["line", "baud_rate"], value: 115200 }),
      ]);
      const retrieved = await client.serial.ports.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.line.baudRate).toBe(115200);
      expect(retrieved.path).toBe("/dev/ttyUSB0");
      expect(retrieved.rack).toBe(rack.key);
    });

    it("should throw a NotFoundError for a missing port", async () => {
      await expect(
        client.serial.ports.dispatch(
          uuid.create(),
          serial.port.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the port", async () => {
      const s = await create();
      await client.serial.ports.delete(s.key);
      await expect(client.serial.ports.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a port another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.serial.ports.onSet((port) => seen.push(port.key));
      const s = await create();
      await expect.poll(() => seen).toContain(s.key);
      stop();
    });

    it("should receive a port another client renames", async () => {
      const s = await create();
      await other.serial.ports.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.serial.ports.onSet((port) => seen.push(port.name));
      await client.serial.ports.dispatch(
        s.key,
        serial.port.set({ path: ["name"], value: "Streamed" }),
      );
      await expect.poll(() => seen).toContain("Streamed");
      stop();
    });

    it("should drop a port another client deletes", async () => {
      const s = await create();
      await other.serial.ports.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.serial.ports.onDelete((key) => deleted.push(key));
      await client.serial.ports.delete(s.key);
      await expect.poll(() => deleted).toContain(s.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a port in a subscribed search", async () => {
      const token = `serial${Math.random().toString(36).slice(2)}`;
      const s = await create(token);
      const params = { searchTerm: token, types: ["serial_port" as const] };
      expect(await client.resources.search(params)).toHaveLength(1);
      const list = client.resources.watch(params);
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.serial.ports.dispatch(
        s.key,
        serial.port.set({ path: ["name"], value: `${token} renamed` }),
      );
      const key = resource.idToString(serial.port.resourceID(s.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${token} renamed`);
    });
  });

  describe("group", () => {
    it("should move a port into a group of its rack and back out", async () => {
      const rackID = { type: "rack" as const, key: String(rack.key) };
      const g = await client.groups.create({ name: "Pumps", parent: rackID });
      const { key } = await create();
      const id = serial.port.resourceID(key);
      await client.batch.send(
        client.groups.moveRequests([id], group.resourceID(g.key)),
      );
      expect((await client.serial.ports.retrieve({ key })).group).toEqual(g.key);
      const grouped = await client.serial.ports.retrieve({
        where: { groups: [g.key] },
      });
      expect(grouped.map((r) => r.key)).toEqual([key]);
      const loose = await client.serial.ports.retrieve({
        where: { rack: { eq: rack.key }, grouped: false },
      });
      expect(loose.map((r) => r.key)).not.toContain(key);
      await client.batch.send(client.groups.moveRequests([id], rackID));
      expect((await client.serial.ports.retrieve({ key })).group).toBeUndefined();
    });
  });
});
