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
import { NotFoundError, PathError, ValidationError } from "@/index";
import { labjack } from "@/labjack";
import { query } from "@/query";
import { resource } from "@/resource";
import {
  createTestClient,
  expectLive,
  subscribeSearch,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const rename = (name: string): labjack.device.Action =>
  labjack.device.set({ path: ["name"], value: name });

const createSerial = (): number => Math.floor(Math.random() * 0xfffffffe) + 1;

describe("LabJack device", async () => {
  await other.connect();
  const rack = await client.racks.create({ name: "labjack-device-test" });
  const createNew = (name = "T7"): labjack.device.New => ({
    rack: rack.key,
    name,
    serial: createSerial(),
    connection: "LJM_ctUSB",
    model: "t7",
    ports: { model: "t7" },
  });
  const create = async (name?: string): Promise<labjack.device.Device> =>
    await client.labjack.devices.create(createNew(name));

  describe("create", () => {
    it("should mint a key and store the device", async () => {
      const d = await create();
      expect(d.key).not.toBe("");
      expect(d.identifier).toBe("");
      const retrieved = await client.labjack.devices.retrieve({ key: d.key });
      expect(retrieved).toEqual(d);
    });

    it("should create several devices", async () => {
      const devices = await client.labjack.devices.create([
        createNew("A"),
        createNew("B"),
      ]);
      expect(devices.map((d) => d.name)).toEqual(["A", "B"]);
    });

    it("should create a device again after deleting it", async () => {
      const d = await create();
      await client.labjack.devices.delete(d.key);
      await client.labjack.devices.create(d);
      expect((await client.labjack.devices.retrieve({ key: d.key })).name).toBe(d.name);
    });

    it("should add a created device to a watched search", async () => {
      const token = `ljdev${Math.random().toString(36).slice(2)}`;
      const list = client.labjack.devices.watch({ searchTerm: token });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await waitForStreamLive(client.connection);
      const d = await create(token);
      await expect
        .poll(() => list.getCached()?.records.map(({ key }) => key))
        .toContain(d.key);
    });

    it("should refuse a device whose key exists", async () => {
      const d = await create();
      const created = client.labjack.devices.create({ ...d, name: "Replaced" });
      await expect(created).rejects.toThrow(ValidationError);
      await expect(created).rejects.toThrow("already exists");
      const retrieved = await client.labjack.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe(d.name);
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };
    const createOptimistic = (): labjack.device.New => ({
      ...createNew("Optimistic"),
      key: uuid.create(),
    });

    it("should cache the device before the write commits", async () => {
      const d = createOptimistic();
      let duringWrite: string | undefined;
      await client.labjack.devices.create(d, {
        onOptimistic: () => {
          duringWrite = expectLive(
            client.labjack.devices.watch(d.key ?? "").getCached(),
          ).name;
        },
      });
      expect(duringWrite).toEqual(d.name);
    });

    it("should send a dispatch made during the create after it", async () => {
      const d = createOptimistic();
      const key = d.key ?? "";
      const sending = Promise.withResolvers<void>();
      // Holds the create back so the dispatch would reach the Core first.
      const delayed = createTestClient({
        middleware: [
          async (ctx, next) => {
            if (ctx.target.endsWith("/labjack/device/create")) {
              sending.resolve();
              await sleep.sleep(TimeSpan.milliseconds(200));
            }
            return await next(ctx);
          },
        ],
      });
      await delayed.connect();
      const created = delayed.labjack.devices.create(d);
      await sending.promise;
      const renamed = delayed.labjack.devices.dispatch(key, rename("During"));
      await created;
      await renamed;
      // A client with no cache reads what the Core stored. The shared client can still
      // hold the create from its stream, before the echo of the dispatch arrives.
      const retrieved = await createTestClient().labjack.devices.retrieve({ key });
      expect(retrieved.name).toBe("During");
    });

    it("should send a dispatch made right after the create after it", async () => {
      const d = createOptimistic();
      const key = d.key ?? "";
      const created = client.labjack.devices.create(d, {
        onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)),
      });
      const renamed = client.labjack.devices.dispatch(key, rename("Right after"));
      await created;
      await renamed;
      const retrieved = await client.labjack.devices.retrieve({ key });
      expect(retrieved.name).toBe("Right after");
    });

    it("should drop the optimistic device when the write fails", async () => {
      const d = createOptimistic();
      await expect(
        client.labjack.devices.create(d, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.labjack.devices.watch(d.key ?? "").getCached()).toBeUndefined();
    });

    it("should restore the previous device when a create fails", async () => {
      const d = await create();
      await expect(
        client.labjack.devices.create(
          { ...d, name: "Replacement" },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.labjack.devices.watch(d.key).getCached()).name).toBe(
        d.name,
      );
    });

    it("should restore the device when a delete fails", async () => {
      const d = await create();
      await expect(
        client.labjack.devices.delete(d.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect((await client.labjack.devices.retrieve({ key: d.key })).name).toBe(d.name);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the device", async () => {
      const d = await create();
      const retrieved = await client.labjack.devices.retrieve({
        key: d.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(labjack.device.resourceID(d.key));
    });

    it("should include the status of a device the stream cached", async () => {
      const d = await create();
      await other.labjack.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      await client.labjack.devices.dispatch(d.key, rename("Cached"));
      await expect
        .poll(async () => (await other.labjack.devices.retrieve({ key: d.key })).name)
        .toBe("Cached");
      const retrieved = await other.labjack.devices.retrieve({
        key: d.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(labjack.device.resourceID(d.key));
    });

    it("should update the status of a cached device", async () => {
      const d = await create();
      const params = { key: d.key, includeStatus: true };
      onTestFinished(client.labjack.devices.watch(params).onChange(() => {}));
      await client.labjack.devices.retrieve(params);
      await client.statuses.set({
        owner: labjack.device.resourceID(d.key),
        name: "",
        variant: "warning",
        message: "Device degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, device: d.key },
      });
      await expect
        .poll(() => {
          const cached = client.labjack.devices.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Device degraded");
    });

    it("should filter devices by rack", async () => {
      const d = await create();
      const devices = await client.labjack.devices.retrieve({ rack: rack.key });
      expect(devices.map(({ key }) => key)).toContain(d.key);
    });

    it("should include the statuses of a filtered list", async () => {
      const d = await create();
      const devices = await client.labjack.devices.retrieve({
        rack: rack.key,
        includeStatus: true,
      });
      const listed = devices.find(({ key }) => key === d.key);
      expect(listed?.status?.owner).toEqual(labjack.device.resourceID(d.key));
    });

    it("should update the status of a device in a watched list", async () => {
      const d = await create();
      const list = client.labjack.devices.watch({
        rack: rack.key,
        includeStatus: true,
      });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.statuses.set({
        owner: labjack.device.resourceID(d.key),
        name: "",
        variant: "warning",
        message: "Listed device degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, device: d.key },
      });
      await expect
        .poll(
          () =>
            list.getCached()?.records.find(({ key }) => key === d.key)?.status?.message,
        )
        .toBe("Listed device degraded");
    });

    it("should throw a NotFoundError for a missing device", async () => {
      await expect(
        client.labjack.devices.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("dispatch", () => {
    it("should apply the actions and keep the other fields", async () => {
      const d = await create();
      await client.labjack.devices.dispatch(d.key, [
        rename("Renamed"),
        labjack.device.set({ path: ["identifier"], value: "dev" }),
      ]);
      const retrieved = await client.labjack.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.identifier).toBe("dev");
      expect(retrieved.serial).toBe(d.serial);
    });

    it("should rename the device", async () => {
      const d = await create();
      await client.labjack.devices.rename(d.key, "Renamed");
      const retrieved = await client.labjack.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.serial).toBe(d.serial);
    });

    it("should refuse an empty name and restore the cached name", async () => {
      const d = await create();
      const rename = client.labjack.devices.rename(d.key, "");
      await expect(rename).rejects.toThrow(PathError);
      await expect(rename).rejects.toThrow("name: required");
      expect(expectLive(client.labjack.devices.watch(d.key).getCached()).name).toBe(
        d.name,
      );
    });

    it("should set a channel map of the ports", async () => {
      const d = await create();
      const ch = await client.channels.create({
        name: `lj_di_${Math.random().toString(36).slice(2)}`,
        dataType: "uint8",
        virtual: true,
      });
      await client.labjack.devices.dispatch(
        d.key,
        labjack.device.set({
          path: ["ports", "digital_input"],
          value: { DIO2: ch.key },
        }),
      );
      const retrieved = await client.labjack.devices.retrieve({ key: d.key });
      expect(retrieved.ports).toMatchObject({ digitalInput: { DIO2: ch.key } });
    });

    it.each([
      ["read index", "read_index", "readIndex"],
      ["write state index", "write_state_index", "writeStateIndex"],
    ] as const)(
      "should set and clear the %s in both sessions",
      async (_, wireName, field) => {
        const d = await create();
        const index = await client.channels.create({
          name: `lj_index_${Math.random().toString(36).slice(2)}`,
          dataType: "timestamp",
          isIndex: true,
        });
        await other.labjack.devices.retrieve({ key: d.key });
        await waitForStreamLive(other.connection);
        const local = client.labjack.devices.watch(d.key);
        const remote = other.labjack.devices.watch(d.key);
        const setIndex = async (value: number | null | undefined): Promise<void> => {
          await client.labjack.devices.dispatch(
            d.key,
            labjack.device.set({ path: [wireName], value }),
          );
          const expected = value ?? undefined;
          expect(expectLive(local.getCached())[field]).toBe(expected);
          await expect.poll(() => expectLive(remote.getCached())[field]).toBe(expected);
        };
        await setIndex(index.key);
        await setIndex(undefined);
        await setIndex(index.key);
        await setIndex(null);
      },
    );

    it("should throw a NotFoundError for a missing device", async () => {
      await expect(
        client.labjack.devices.dispatch(uuid.create(), rename("Missing")),
      ).rejects.toThrow(NotFoundError);
    });

    it("should refuse a change of model", async () => {
      const d = await create();
      await expect(
        client.labjack.devices.dispatch(
          d.key,
          labjack.device.set({ path: ["model"], value: "t4" }),
        ),
      ).rejects.toThrow("model: cannot change from t7 to t4");
    });
  });

  describe("delete", () => {
    it("should delete the device", async () => {
      const d = await create();
      await client.labjack.devices.delete(d.key);
      await expect(client.labjack.devices.retrieve({ key: d.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a device another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.labjack.devices.onSet((device) => seen.push(device.key));
      const d = await create();
      await expect.poll(() => seen).toContain(d.key);
      stop();
    });

    it("should receive a device another client updates", async () => {
      const seen: string[] = [];
      const d = await create();
      await other.labjack.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      const stop = other.labjack.devices.onSet((device) => seen.push(device.name));
      await client.labjack.devices.dispatch(d.key, rename("Streamed"));
      await expect.poll(() => seen).toContain("Streamed");
      stop();
    });

    it("should drop a device another client deletes", async () => {
      const d = await create();
      await other.labjack.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.labjack.devices.onDelete((key) => deleted.push(key));
      await client.labjack.devices.delete(d.key);
      await expect.poll(() => deleted).toContain(d.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a device in a subscribed search", async () => {
      const token = `ljdev${Math.random().toString(36).slice(2)}`;
      const d = await create(token);
      expect(
        await client.resources.search({ searchTerm: token, types: ["labjack_device"] }),
      ).toHaveLength(1);
      const list = await subscribeSearch(client, {
        searchTerm: token,
        types: ["labjack_device"],
      });
      await client.labjack.devices.dispatch(d.key, rename(`${token} renamed`));
      const key = resource.idToString(labjack.device.resourceID(d.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${token} renamed`);
    });
  });

  describe("group", () => {
    it("should move a device into a group of its rack and back out", async () => {
      const rackID = { type: "rack" as const, key: String(rack.key) };
      const g = await client.groups.create({ name: "Pumps", parent: rackID });
      const { key } = await create();
      const id = labjack.device.resourceID(key);
      await client.batch.send(
        client.groups.moveRequests([id], group.resourceID(g.key)),
      );
      expect((await client.labjack.devices.retrieve({ key })).group).toEqual(g.key);
      const grouped = await client.labjack.devices.retrieve({
        where: { groups: [g.key] },
      });
      expect(grouped.map((r) => r.key)).toEqual([key]);
      const loose = await client.labjack.devices.retrieve({
        where: { rack: { eq: rack.key }, grouped: false },
      });
      expect(loose.map((r) => r.key)).not.toContain(key);
      await client.batch.send(client.groups.moveRequests([id], rackID));
      expect((await client.labjack.devices.retrieve({ key })).group).toBeUndefined();
    });
  });
});
