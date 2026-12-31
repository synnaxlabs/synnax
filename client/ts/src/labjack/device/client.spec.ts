// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sleep, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import { NotFoundError, PathError, type Synnax, ValidationError } from "@/index";
import { labjack } from "@/labjack";
import { query } from "@/query";
import {
  createTestClient,
  expectGroupMove,
  expectLive,
  expectProjectMove,
  expectSearchRename,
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
  const createNew = (name = uniqueName("T7")): labjack.device.New => ({
    rack: rack.key,
    name,
    serial: createSerial(),
    connection: "LJM_ctUSB",
    model: "t7",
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
      const [a, b] = [uniqueName("A"), uniqueName("B")];
      const devices = await client.labjack.devices.create([createNew(a), createNew(b)]);
      expect(devices.map((d) => d.name)).toEqual([a, b]);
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
      ...createNew(uniqueName("Optimistic")),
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
      const name = uniqueName("During");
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
      const renamed = delayed.labjack.devices.dispatch(key, rename(name));
      await created;
      await renamed;
      // A client with no cache reads what the Core stored. The shared client can still
      // hold the create from its stream, before the echo of the dispatch arrives.
      const retrieved = await createTestClient().labjack.devices.retrieve({ key });
      expect(retrieved.name).toBe(name);
    });

    it("should send a dispatch made right after the create after it", async () => {
      const name = uniqueName("Right after");
      const d = createOptimistic();
      const key = d.key ?? "";
      const created = client.labjack.devices.create(d, {
        onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)),
      });
      const renamed = client.labjack.devices.dispatch(key, rename(name));
      await created;
      await renamed;
      const retrieved = await client.labjack.devices.retrieve({ key });
      expect(retrieved.name).toBe(name);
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
      const name = uniqueName("Cached");
      const d = await create();
      await other.labjack.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      await client.labjack.devices.dispatch(d.key, rename(name));
      await expect
        .poll(async () => (await other.labjack.devices.retrieve({ key: d.key })).name)
        .toBe(name);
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
      const name = uniqueName("Renamed");
      const d = await create();
      await client.labjack.devices.dispatch(d.key, [
        rename(name),
        labjack.device.set({ path: ["identifier"], value: "dev" }),
      ]);
      const retrieved = await client.labjack.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe(name);
      expect(retrieved.identifier).toBe("dev");
      expect(retrieved.serial).toBe(d.serial);
    });

    it("should rename the device", async () => {
      const name = uniqueName("Renamed");
      const d = await create();
      await client.labjack.devices.rename(d.key, name);
      const retrieved = await client.labjack.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe(name);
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

  describe("replace", () => {
    it("should move the hardware of the replacement and delete it", async () => {
      const [old, next] = [await create(), await create()];
      await client.labjack.devices.replace(old.key, next.key);
      const replaced = await client.labjack.devices.retrieve({ key: old.key });
      expect(replaced.name).toBe(old.name);
      expect(replaced.serial).toBe(next.serial);
      await expect(client.labjack.devices.retrieve({ key: next.key })).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should reach another client", async () => {
      await waitForStreamLive(other.connection);
      const [old, next] = [await create(), await create()];
      await other.labjack.devices.retrieve({ key: old.key });
      await client.labjack.devices.replace(old.key, next.key);
      await expect
        .poll(
          async () => (await other.labjack.devices.retrieve({ key: old.key })).serial,
        )
        .toBe(next.serial);
    });

    it("should list the replacement until the Core answers", async () => {
      const [old, next] = [await create(), await create()];
      const sending = Promise.withResolvers<void>();
      const answer = Promise.withResolvers<void>();
      const delayed = createTestClient({
        middleware: [
          async (ctx, send) => {
            if (ctx.target.endsWith("/labjack/device/replace")) {
              sending.resolve();
              await answer.promise;
            }
            return await send(ctx);
          },
        ],
      });
      await delayed.connect();
      const list = delayed.labjack.devices.watch({ rack: rack.key });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      const keys = () => list.getCached()?.records.map(({ key }) => key);
      const replaced = delayed.labjack.devices.replace(old.key, next.key);
      await sending.promise;
      expect(keys()).toContain(next.key);
      answer.resolve();
      await replaced;
      expect(keys()).not.toContain(next.key);
      expect(keys()).toContain(old.key);
    });

    describe("with another model", () => {
      const createRead = async (device: labjack.device.Key, ports: string[]) => {
        const channels = await client.channels.create(
          ports.map(() => ({
            name: uniqueName("c").replaceAll("-", "_"),
            dataType: "float32",
            virtual: true,
          })),
        );
        const { key } = await rack.createTask({
          name: uniqueName("read"),
          type: "labjack_read",
          config: {
            device,
            channels: ports.map((port, i) => ({
              key: port,
              type: "analog",
              port,
              channel: channels[i].key,
            })),
          },
        });
        const stored = async (from: Synnax = client): Promise<string[]> => {
          const { config } = await from.tasks.retrieve({ key });
          const entries = config as { channels: { port: string; disabled: boolean }[] };
          return entries.channels.map(({ port, disabled }) =>
            disabled ? "off" : port,
          );
        };
        return { key, channels, stored };
      };
      const createT4 = async (): Promise<labjack.device.Device> =>
        await client.labjack.devices.create({ ...createNew(), model: "t4" });

      it("should plan the change and make none on a dry run", async () => {
        const [old, t4] = [await create(), await createT4()];
        const { key, channels, stored } = await createRead(old.key, ["AIN0", "AIN12"]);
        const plan = await client.labjack.devices.replace(old.key, t4.key, {
          dryRun: true,
        });
        expect(plan.unfit).toEqual([
          {
            channels: [channels[1].key],
            address: "AIN12",
            task: key,
            reason: "a T4 has no port AIN12",
            noAddress: false,
          },
        ]);
        expect(plan.adjusted).toEqual([
          { channels: [channels[0].key], note: "coarser readings (12-bit)" },
        ]);
        expect(plan.allOff).toEqual([]);
        expect(await stored()).toEqual(["AIN0", "AIN12"]);
        expect((await client.labjack.devices.retrieve({ key: t4.key })).key).toBe(
          t4.key,
        );
      });

      it("should move and switch off the channels, and cache the task", async () => {
        const [old, t4] = [await create(), await createT4()];
        const { key, channels, stored } = await createRead(old.key, [
          "AIN0",
          "AIN12",
          "AIN13",
        ]);
        await client.tasks.retrieve({ key });
        const { moved } = await client.labjack.devices.replace(old.key, t4.key, {
          ports: [
            { channel: channels[1].handle, port: 1 },
            { channel: channels[2].key },
          ],
        });
        expect(moved.map(({ to }) => to.address)).toEqual(["AIN1"]);
        const cached = client.tasks.watch(key).getCached();
        if (!query.isLive(cached)) throw new Error("the task is not cached");
        expect(cached.payload.config).toMatchObject({
          channels: [{ port: "AIN0" }, { port: "AIN1" }, { disabled: true }],
        });
        expect(await stored(other)).toEqual(["AIN0", "AIN1", "off"]);
        const { model, serial } = await other.labjack.devices.retrieve({
          key: old.key,
        });
        expect({ model, serial }).toEqual({ model: "t4", serial: t4.serial });
      });

      it("should name the task that has no channels on", async () => {
        const [old, t4] = [await create(), await createT4()];
        const { key, channels } = await createRead(old.key, ["AIN12"]);
        const { allOff } = await client.labjack.devices.replace(old.key, t4.key, {
          ports: [{ channel: channels[0].key }],
        });
        expect(allOff).toEqual([key]);
      });

      it("should keep both devices when a channel is left out", async () => {
        const [old, t4] = [await create(), await createT4()];
        const { stored } = await createRead(old.key, ["AIN12"]);
        await expect(client.labjack.devices.replace(old.key, t4.key)).rejects.toThrow(
          "do not fit the replacement",
        );
        expect(await stored()).toEqual(["AIN12"]);
        const { serial } = await client.labjack.devices.retrieve({ key: old.key });
        expect(serial).toBe(old.serial);
        expect((await client.labjack.devices.retrieve({ key: t4.key })).key).toBe(
          t4.key,
        );
      });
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
      const name = uniqueName("Streamed");
      const seen: string[] = [];
      const d = await create();
      await other.labjack.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      const stop = other.labjack.devices.onSet((device) => seen.push(device.name));
      await client.labjack.devices.dispatch(d.key, rename(name));
      await expect.poll(() => seen).toContain(name);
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
      await expectSearchRename(
        client,
        labjack.device.resourceID(d.key),
        token,
        async (to) => await client.labjack.devices.dispatch(d.key, rename(to)),
      );
    });
  });

  describe("group", () => {
    it("should move a device into a group of its rack and back out", async () => {
      const { key } = await create();
      await expectGroupMove({
        client,
        rack: rack.key,
        records: client.labjack.devices,
        key,
        id: labjack.device.resourceID(key),
      });
    });
  });

  describe("project", () => {
    it("should move a device into a project and back out", async () => {
      const { key } = await create();
      await expectProjectMove({ client, records: client.labjack.devices, key });
    });
  });
});
