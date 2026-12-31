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

import { NotFoundError, ValidationError } from "@/index";
import { ni } from "@/ni";
import { query } from "@/query";
import {
  countRequests,
  createTestClient,
  expectGroupMove,
  expectLive,
  expectProjectMove,
  expectSearchRename,
  RECONCILE_RETRY,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const rename = (value: string): ni.device.Action =>
  ni.device.set({ path: ["name"], value });

describe("NI device", async () => {
  await other.connect();
  const rack = await client.racks.create({ name: "ni-device-test" });
  const create = async (name = uniqueName("Dev1")): Promise<ni.device.Device> =>
    await client.ni.devices.create({
      rack: rack.key,
      name,
      resourceName: id.create(),
      model: "PXIe-4300",
    });

  describe("create", () => {
    it("should apply a dispatch sent right after the create", async () => {
      const name = uniqueName("Right after");
      const key = uuid.create();
      const created = client.ni.devices.create(
        {
          key,
          rack: rack.key,
          name: uniqueName("Dev1"),
          resourceName: id.create(),
          model: "PXIe-4300",
        },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.ni.devices.dispatch(
        key,
        ni.device.set({ path: ["name"], value: name }),
      );
      await created;
      await renamed;
      expect((await client.ni.devices.retrieve({ key })).name).toBe(name);
    });

    it("should mint a key and store the device", async () => {
      const d = await create();
      expect(d.key).not.toBe("");
      expect(d.identifier).toBeUndefined();
      const retrieved = await client.ni.devices.retrieve({ key: d.key });
      expect(retrieved).toEqual(d);
    });

    it("should create several devices", async () => {
      const [a, b] = [uniqueName("A"), uniqueName("B")];
      const devices = await client.ni.devices.create([
        { rack: rack.key, name: a, resourceName: id.create(), model: "USB-6001" },
        { rack: rack.key, name: b, resourceName: id.create(), model: "USB-6001" },
      ]);
      expect(devices.map((d) => d.name)).toEqual([a, b]);
    });

    it("should create a device again after deleting it", async () => {
      const d = await create();
      await client.ni.devices.delete(d.key);
      await client.ni.devices.create(d);
      expect((await client.ni.devices.retrieve({ key: d.key })).name).toBe(d.name);
    });

    it("should add a created device to a watched search", async () => {
      const token = `nidev${Math.random().toString(36).slice(2)}`;
      const list = client.ni.devices.watch({ searchTerm: token });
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
      const created = client.ni.devices.create({ ...d, name: "Replaced" });
      await expect(created).rejects.toThrow(ValidationError);
      await expect(created).rejects.toThrow("already exists");
      const retrieved = await client.ni.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe(d.name);
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };
    const createNew = (): ni.device.New => ({
      key: uuid.create(),
      rack: rack.key,
      name: uniqueName("Optimistic"),
      resourceName: id.create(),
      model: "PXIe-4300",
    });

    it("should cache the device before the write commits", async () => {
      const d = createNew();
      let duringWrite: string | undefined;
      await client.ni.devices.create(d, {
        onOptimistic: () => {
          duringWrite = expectLive(
            client.ni.devices.watch(d.key ?? "").getCached(),
          ).name;
        },
      });
      expect(duringWrite).toEqual(d.name);
    });

    it("should drop the optimistic device when the write fails", async () => {
      const d = createNew();
      await expect(client.ni.devices.create(d, { onOptimistic: fail })).rejects.toBe(
        WRITE_FAILED,
      );
      expect(client.ni.devices.watch(d.key ?? "").getCached()).toBeUndefined();
    });

    it("should restore the previous device when a create fails", async () => {
      const d = await create();
      await expect(
        client.ni.devices.create({ ...d, name: "Replacement" }, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.ni.devices.watch(d.key).getCached()).name).toBe(d.name);
    });

    it("should restore the device when a delete fails", async () => {
      const d = await create();
      await expect(
        client.ni.devices.delete(d.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect((await client.ni.devices.retrieve({ key: d.key })).name).toBe(d.name);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the device", async () => {
      const d = await create();
      const retrieved = await client.ni.devices.retrieve({
        key: d.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(ni.device.resourceID(d.key));
    });

    it("should include the status of a device the stream cached", async () => {
      const name = uniqueName("Cached");
      const d = await create();
      await other.ni.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      await client.ni.devices.dispatch(d.key, rename(name));
      await expect
        .poll(async () => (await other.ni.devices.retrieve({ key: d.key })).name)
        .toBe(name);
      const retrieved = await other.ni.devices.retrieve({
        key: d.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(ni.device.resourceID(d.key));
    });

    it("should update the status of a cached device", async () => {
      const d = await create();
      const params = { key: d.key, includeStatus: true };
      onTestFinished(client.ni.devices.watch(params).onChange(() => {}));
      await client.ni.devices.retrieve(params);
      await client.statuses.set({
        owner: ni.device.resourceID(d.key),
        name: "",
        variant: "warning",
        message: "Device degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, device: d.key },
      });
      await expect
        .poll(() => {
          const cached = client.ni.devices.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Device degraded");
    });

    it("should filter devices by rack", async () => {
      const d = await create();
      const devices = await client.ni.devices.retrieve({ rack: rack.key });
      expect(devices.map(({ key }) => key)).toContain(d.key);
    });

    it("should include the statuses of a filtered list", async () => {
      const d = await create();
      const devices = await client.ni.devices.retrieve({
        rack: rack.key,
        includeStatus: true,
      });
      const listed = devices.find(({ key }) => key === d.key);
      expect(listed?.status?.owner).toEqual(ni.device.resourceID(d.key));
    });

    it("should update the status of a device in a watched list", async () => {
      const d = await create();
      const list = client.ni.devices.watch({ rack: rack.key, includeStatus: true });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.statuses.set({
        owner: ni.device.resourceID(d.key),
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
      await expect(client.ni.devices.retrieve({ key: uuid.create() })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("dispatch", () => {
    it("should rename and keep the other fields", async () => {
      const name = uniqueName("Renamed");
      const d = await create();
      await client.ni.devices.rename(d.key, name);
      const retrieved = await client.ni.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe(name);
      expect(retrieved.resourceName).toBe(d.resourceName);
    });

    it("should keep edits to different fields from separate dispatches", async () => {
      const name = uniqueName("Renamed");
      const d = await create();
      await client.ni.devices.dispatch(
        d.key,
        ni.device.set({ path: ["name"], value: name }),
      );
      await client.ni.devices.dispatch(
        d.key,
        ni.device.set({ path: ["model"], value: "Rev B" }),
      );
      const retrieved = await client.ni.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe(name);
      expect(retrieved.model).toBe("Rev B");
      expect(retrieved.resourceName).toBe(d.resourceName);
    });

    it("should throw a NotFoundError for a missing device", async () => {
      await expect(
        client.ni.devices.dispatch(
          uuid.create(),
          ni.device.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });

    it("should throw a NotFoundError for a missing device with no actions", async () => {
      await expect(client.ni.devices.dispatch(uuid.create(), [])).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should resolve with no actions for an existing device", async () => {
      const d = await create();
      await expect(client.ni.devices.dispatch(d.key, [])).resolves.toBeUndefined();
    });

    it(
      "should resolve once the Core stores the actions, with no retrieve",
      { retry: RECONCILE_RETRY },
      async () => {
        const name = uniqueName("Stored");
        const d = await create();
        await client.ni.devices.retrieve({ key: d.key });
        const count = await countRequests(client);
        await client.ni.devices.dispatch(
          d.key,
          ni.device.set({ path: ["name"], value: name }),
        );
        expect(count.to("/ni/device/retrieve")).toEqual([]);
        expect(expectLive(client.ni.devices.watch(d.key).getCached()).name).toBe(name);
      },
    );

    it(
      "should clear a cached chassis that a dispatch sets to null",
      { retry: RECONCILE_RETRY },
      async () => {
        const chassis = await client.ni.chassis.create({
          rack: rack.key,
          name: uniqueName("PXI1"),
          resourceName: id.create(),
          model: "PXIe-1083",
        });
        const d = await client.ni.devices.create({
          rack: rack.key,
          name: uniqueName("Dev1"),
          resourceName: id.create(),
          model: "PXIe-4300",
          chassis: chassis.key,
        });
        await other.ni.devices.retrieve({ key: d.key });
        await waitForStreamLive(other.connection);
        expect(expectLive(other.ni.devices.watch(d.key).getCached()).chassis).toBe(
          chassis.key,
        );
        const count = await countRequests(other);
        const serial = id.create();
        await client.ni.devices.dispatch(d.key, [
          ni.device.set({ path: ["serial"], value: serial }),
          ni.device.set({ path: ["chassis"], value: null }),
        ]);
        await expect
          .poll(() => expectLive(other.ni.devices.watch(d.key).getCached()).serial)
          .toBe(serial);
        expect(
          expectLive(other.ni.devices.watch(d.key).getCached()).chassis,
        ).toBeUndefined();
        expect(count.to("/ni/device/retrieve")).toEqual([]);
      },
    );

    it("should keep the last of several dispatches after the echoes arrive", async () => {
      const name = uniqueName("Second");
      const d = await create();
      await other.ni.devices.retrieve({ key: d.key });
      await client.ni.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      await Promise.all([
        client.ni.devices.dispatch(d.key, rename(uniqueName("First"))),
        client.ni.devices.dispatch(d.key, rename(name)),
      ]);
      await expect
        .poll(() => expectLive(other.ni.devices.watch(d.key).getCached()).name)
        .toBe(name);
      expect(expectLive(client.ni.devices.watch(d.key).getCached()).name).toBe(name);
    });
  });

  describe("replace", () => {
    it("should move the hardware of the replacement and delete it", async () => {
      const [old, next] = [await create(), await create()];
      await client.ni.devices.replace(old.key, next.key);
      const replaced = await client.ni.devices.retrieve({ key: old.key });
      expect(replaced.name).toBe(old.name);
      expect(replaced.resourceName).toBe(next.resourceName);
      await expect(client.ni.devices.retrieve({ key: next.key })).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should reach another client", async () => {
      await waitForStreamLive(other.connection);
      const [old, next] = [await create(), await create()];
      await other.ni.devices.retrieve({ key: old.key });
      await client.ni.devices.replace(old.key, next.key);
      await expect
        .poll(
          async () => (await other.ni.devices.retrieve({ key: old.key })).resourceName,
        )
        .toBe(next.resourceName);
    });

    it("should move the channel of a port that another model does not have", async () => {
      const createModel = async (model: string, ports: number) =>
        await client.ni.devices.create({
          rack: rack.key,
          name: uniqueName("card"),
          resourceName: id.create(),
          model,
          hardware: ni.device.hardwareZ.parse({
            analogInputs: Array.from({ length: ports }, (_, port) => ({ port })),
          }),
        });
      const old = await createModel("PXIe-6363", 32);
      const next = await createModel("PXIe-6341", 16);
      const ch = await client.channels.create({
        name: uniqueName("c").replaceAll("-", "_"),
        dataType: "float32",
        virtual: true,
      });
      const { key } = await rack.createTask({
        name: uniqueName("read"),
        type: "ni_analog_read",
        config: {
          channels: [
            {
              key: "a",
              type: "ai_voltage",
              device: old.key,
              port: 20,
              channel: ch.key,
            },
          ],
        },
      });
      const { unfit } = await client.ni.devices.replace(old.key, next.key, {
        dryRun: true,
      });
      expect(unfit).toMatchObject([{ address: "ai20", noAddress: false }]);
      await client.ni.devices.replace(old.key, next.key, {
        ports: [{ channel: ch.key, port: "ai3" }],
      });
      const { config } = await client.tasks.retrieve({ key });
      expect(config).toMatchObject({ channels: [{ port: 3, disabled: false }] });
      expect((await client.ni.devices.retrieve({ key: old.key })).model).toBe(
        "PXIe-6341",
      );
    });
  });

  describe("delete", () => {
    it("should delete the device", async () => {
      const d = await create();
      await client.ni.devices.delete(d.key);
      await expect(client.ni.devices.retrieve({ key: d.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a device another client creates from the stream", async () => {
      await waitForStreamLive(other.connection);
      const seen: Array<[string, query.SetOrigin, boolean]> = [];
      const stop = other.ni.devices.onSet((device, origin, added) =>
        seen.push([device.key, origin, added]),
      );
      const d = await create();
      await expect.poll(() => seen).toContainEqual([d.key, "stream", true]);
      stop();
    });

    it("should not mark a stream set of a cached device as added", async () => {
      const d = await create();
      await other.ni.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      const seen: Array<[query.SetOrigin, boolean]> = [];
      // Other spec files create devices on the same Core at the same time.
      const stop = other.ni.devices.onSet((device, origin, added) => {
        if (device.key === d.key) seen.push([origin, added]);
      });
      await client.ni.devices.dispatch(d.key, rename(uniqueName("Added")));
      await expect.poll(() => seen).toContainEqual(["stream", false]);
      expect(seen.some(([, added]) => added)).toBe(false);
      stop();
    });

    it("should report a device that a fetch reads with the fetch origin", async () => {
      const d = await create();
      const fresh = createTestClient();
      const seen: Array<[string, query.SetOrigin]> = [];
      const stop = fresh.ni.devices.onSet((device, origin) =>
        seen.push([device.key, origin]),
      );
      await fresh.ni.devices.retrieve({ key: d.key });
      expect(seen).toEqual([[d.key, "fetch"]]);
      stop();
    });

    it("should report a device this client creates with the local origin", async () => {
      const seen: Array<[string, query.SetOrigin]> = [];
      const stop = client.ni.devices.onSet((device, origin) =>
        seen.push([device.key, origin]),
      );
      const d = await create();
      expect(seen.find(([key]) => key === d.key)?.[1]).toBe("local");
      stop();
    });

    it("should receive a device another client updates", async () => {
      const name = uniqueName("Streamed");
      const seen: string[] = [];
      const d = await create();
      await other.ni.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      const stop = other.ni.devices.onSet((device) => seen.push(device.name));
      await client.ni.devices.dispatch(d.key, rename(name));
      await expect.poll(() => seen).toContain(name);
      stop();
    });

    it("should drop a device another client deletes", async () => {
      const d = await create();
      await other.ni.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.ni.devices.onDelete((key) => deleted.push(key));
      await client.ni.devices.delete(d.key);
      await expect.poll(() => deleted).toContain(d.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a device in a subscribed search", async () => {
      const token = `nidev${Math.random().toString(36).slice(2)}`;
      const d = await create(token);
      await expectSearchRename(
        client,
        ni.device.resourceID(d.key),
        token,
        async (to) => await client.ni.devices.dispatch(d.key, rename(to)),
      );
    });
  });

  describe("group", () => {
    it("should move a device into a group of its rack and back out", async () => {
      const { key } = await create();
      await expectGroupMove({
        client,
        rack: rack.key,
        records: client.ni.devices,
        key,
        id: ni.device.resourceID(key),
      });
    });
  });

  describe("project", () => {
    it("should move a device into a project and back out", async () => {
      const { key } = await create();
      await expectProjectMove({ client, records: client.ni.devices, key });
    });
  });
});
