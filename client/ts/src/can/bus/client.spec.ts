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

import { can } from "@/can";
import { NotFoundError, ValidationError } from "@/index";
import { query } from "@/query";
import { resource } from "@/resource";
import { createTestClient, expectLive, waitForStreamLive } from "@/testutil";

const client = createTestClient();
const other = createTestClient();

describe("CAN bus", async () => {
  await other.connect();
  const rack = await client.racks.create({ name: "can-bus-test" });
  const createNew = (name = "Engine bus"): can.bus.New => ({
    rack: rack.key,
    name,
    adapter: { backend: "socketcan", interface: "can0" },
  });
  const create = async (name?: string): Promise<can.bus.Bus> =>
    await client.can.buses.create(createNew(name));

  describe("create", () => {
    it("should mint a key and store the bus", async () => {
      const s = await create();
      expect(s.key).not.toBe("");
      expect(await client.can.buses.retrieve({ key: s.key })).toEqual(s);
    });

    it("should keep the channels that deploys made", async () => {
      const [index, lat, cmd] = await client.channels.create([
        { name: id.create(), dataType: "timestamp", isIndex: true },
        { name: id.create(), dataType: "float64", virtual: true },
        { name: id.create(), dataType: "float64", virtual: true },
      ]);
      const s = await client.can.buses.create({
        ...createNew(),
        reads: { "entry#message": { index: index.key, channels: { "/lat": lat.key } } },
        writes: { "target#cmd": { channel: cmd.key } },
      });
      const retrieved = await client.can.buses.retrieve({ key: s.key });
      expect(retrieved.reads).toEqual({
        "entry#message": { index: index.key, channels: { "/lat": lat.key } },
      });
      expect(retrieved.writes).toEqual({ "target#cmd": { channel: cmd.key } });
    });

    it("should set the reads and writes of a bus", async () => {
      const [index, lat, cmd] = await client.channels.create([
        { name: `can_time_${id.create()}`, dataType: "timestamp", isIndex: true },
        { name: `can_rpm_${id.create()}`, dataType: "float64", virtual: true },
        { name: `can_cmd_${id.create()}`, dataType: "float64", virtual: true },
      ]);
      const p = await create();
      const reads = {
        "entry#message": { index: index.key, channels: { "/lat_deg": lat.key } },
      };
      const writes = { "target#cmd_v": { channel: cmd.key } };
      await client.can.buses.dispatch(p.key, [
        can.bus.set({ path: ["reads"], value: reads }),
        can.bus.set({ path: ["writes"], value: writes }),
      ]);
      const retrieved = await client.can.buses.retrieve({ key: p.key });
      expect(retrieved.reads).toEqual(reads);
      expect(retrieved.writes).toEqual(writes);
    });

    it("should create several buses", async () => {
      const buses = await client.can.buses.create([createNew("A"), createNew("B")]);
      expect(buses.map((s) => s.name)).toEqual(["A", "B"]);
    });

    it("should apply a dispatch sent right after the create", async () => {
      const key = uuid.create();
      const created = client.can.buses.create(
        { ...createNew(), key },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.can.buses.dispatch(
        key,
        can.bus.set({ path: ["name"], value: "Right after" }),
      );
      await created;
      await renamed;
      const retrieved = await client.can.buses.retrieve({ key });
      expect(retrieved.name).toBe("Right after");
    });

    it("should throw a ValidationError for a key that another bus holds", async () => {
      const s = await create();
      await expect(client.can.buses.create({ ...s, name: "Other" })).rejects.toSatisfy(
        ValidationError.matches,
      );
      const retrieved = await client.can.buses.retrieve({ key: s.key });
      expect(retrieved.name).toBe(s.name);
    });

    it("should throw a ValidationError for a missing rack", async () => {
      await expect(
        client.can.buses.create({ ...createNew(), rack: 999_999 }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the bus", async () => {
      const s = await create();
      const retrieved = await client.can.buses.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(can.bus.resourceID(s.key));
    });

    it("should update the status of a cached bus", async () => {
      const s = await create();
      const params = { key: s.key, includeStatus: true };
      onTestFinished(client.can.buses.watch(params).onChange(() => {}));
      await client.can.buses.retrieve(params);
      await client.statuses.set({
        owner: can.bus.resourceID(s.key),
        name: s.name,
        variant: "success",
        message: "Connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, bus: s.key },
      });
      await expect
        .poll(() => {
          const cached = client.can.buses.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Connected");
    });

    it("should update the status of a bus in a watched list", async () => {
      const s = await create();
      const list = client.can.buses.watch({ rack: rack.key, includeStatus: true });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.statuses.set({
        owner: can.bus.resourceID(s.key),
        name: s.name,
        variant: "warning",
        message: "Degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, bus: s.key },
      });
      await expect
        .poll(
          () =>
            list.getCached()?.records.find(({ key }) => key === s.key)?.status?.message,
        )
        .toBe("Degraded");
    });

    it("should filter buses by rack", async () => {
      const s = await create();
      const buses = await client.can.buses.retrieve({ rack: rack.key });
      expect(buses.map(({ key }) => key)).toContain(s.key);
    });

    it("should throw a NotFoundError for a missing bus", async () => {
      await expect(client.can.buses.retrieve({ key: uuid.create() })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic bus when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.can.buses.create({ ...createNew(), key }, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.can.buses.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the bus when a delete fails", async () => {
      const s = await create();
      await expect(client.can.buses.delete(s.key, { onOptimistic: fail })).rejects.toBe(
        WRITE_FAILED,
      );
      expect(expectLive(client.can.buses.watch(s.key).getCached()).name).toBe(s.name);
    });
  });

  describe("order", () => {
    const createNamed = async (r: number, names: string[]): Promise<can.bus.Bus[]> =>
      await client.can.buses.create(
        names.map((name): can.bus.New => ({ ...createNew(name), rack: r })),
      );

    it("should retrieve buses by name, ignoring case", async () => {
      const r = await client.racks.create({ name: "can-order" });
      await createNamed(r.key, ["beta", "Alpha", "gamma"]);
      const buses = await client.can.buses.retrieve({
        rack: r.key,
        order: { field: "name" },
      });
      expect(buses.map(({ name }) => name)).toEqual(["Alpha", "beta", "gamma"]);
    });

    it("should place a created bus in a watched list by name", async () => {
      const r = await client.racks.create({ name: "can-order-watch" });
      await createNamed(r.key, ["alpha", "Gamma"]);
      const list = client.can.buses.watch({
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
    it("should apply the actions to the cached bus before the Core replies", async () => {
      const s = await create();
      await client.can.buses.retrieve({ key: s.key });
      const sent = client.can.buses.dispatch(
        s.key,
        can.bus.set({ path: ["name"], value: "Pending" }),
      );
      expect(expectLive(client.can.buses.watch(s.key).getCached()).name).toBe(
        "Pending",
      );
      await sent;
    });

    it("should roll the cached bus back when the Core refuses", async () => {
      const s = await create();
      await client.can.buses.retrieve({ key: s.key });
      await expect(
        client.can.buses.dispatch(s.key, can.bus.set({ path: ["name"], value: "" })),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.can.buses.watch(s.key).getCached()).name).toBe(s.name);
    });

    it("should refuse an action the cached bus cannot hold", async () => {
      const s = await create();
      await client.can.buses.retrieve({ key: s.key });
      await expect(
        client.can.buses.dispatch(
          s.key,
          can.bus.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow();
      expect((await client.can.buses.retrieve({ key: s.key })).key).toBe(s.key);
    });

    it("should apply the actions and keep the other fields", async () => {
      const s = await create();
      await client.can.buses.dispatch(s.key, [
        can.bus.set({ path: ["name"], value: "Renamed" }),
        can.bus.set({ path: ["bitrate"], value: 250000 }),
      ]);
      const retrieved = await client.can.buses.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.bitrate).toBe(250000);
      expect(retrieved.adapter).toEqual({ backend: "socketcan", interface: "can0" });
      expect(retrieved.rack).toBe(rack.key);
    });

    it("should set the interface of the adapter", async () => {
      const s = await create();
      await client.can.buses.dispatch(
        s.key,
        can.bus.set({ path: ["adapter", "interface"], value: "vcan1" }),
      );
      expect((await client.can.buses.retrieve({ key: s.key })).adapter).toEqual({
        backend: "socketcan",
        interface: "vcan1",
      });
    });

    it("should clear CAN FD from the cached bus and the Core", async () => {
      const s = await create();
      await client.can.buses.dispatch(
        s.key,
        can.bus.set({ path: ["fd"], value: { data_bitrate: 2000000 } }),
      );
      await client.can.buses.retrieve({ key: s.key });
      await client.can.buses.dispatch(
        s.key,
        can.bus.set({ path: ["fd"], value: null }),
      );
      expect(expectLive(client.can.buses.watch(s.key).getCached()).fd).toBeUndefined();
      expect((await client.can.buses.retrieve({ key: s.key })).fd).toBeUndefined();
    });

    it("should throw a NotFoundError for a missing bus", async () => {
      await expect(
        client.can.buses.dispatch(
          uuid.create(),
          can.bus.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the bus", async () => {
      const s = await create();
      await client.can.buses.delete(s.key);
      await expect(client.can.buses.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a bus another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.can.buses.onSet((bus) => seen.push(bus.key));
      const s = await create();
      await expect.poll(() => seen).toContain(s.key);
      stop();
    });

    it("should receive a bus another client renames", async () => {
      const s = await create();
      await other.can.buses.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.can.buses.onSet((bus) => seen.push(bus.name));
      await client.can.buses.dispatch(
        s.key,
        can.bus.set({ path: ["name"], value: "Streamed" }),
      );
      await expect.poll(() => seen).toContain("Streamed");
      stop();
    });

    it("should drop a bus another client deletes", async () => {
      const s = await create();
      await other.can.buses.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.can.buses.onDelete((key) => deleted.push(key));
      await client.can.buses.delete(s.key);
      await expect.poll(() => deleted).toContain(s.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a bus in a subscribed search", async () => {
      const token = `can${Math.random().toString(36).slice(2)}`;
      const s = await create(token);
      const params = { searchTerm: token, types: ["can_bus" as const] };
      expect(await client.resources.search(params)).toHaveLength(1);
      const list = client.resources.watch(params);
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.can.buses.dispatch(
        s.key,
        can.bus.set({ path: ["name"], value: `${token} renamed` }),
      );
      const key = resource.idToString(can.bus.resourceID(s.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${token} renamed`);
    });
  });
});
