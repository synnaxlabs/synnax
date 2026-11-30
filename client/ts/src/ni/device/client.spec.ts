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

import { NotFoundError, ValidationError } from "@/index";
import { ni } from "@/ni";
import { query } from "@/query";
import { resource } from "@/resource";
import {
  createTestClient,
  expectLive,
  requestsTo,
  spyOnSend,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const configuration = (name: string): ni.device.ConfigurationUpdate => ({
  group: "configuration",
  name,
  analogInput: { channels: {} },
  analogOutput: {},
  counterInput: {},
  digitalInput: {},
  digitalOutput: {},
});

describe("NI device", async () => {
  await other.connect();
  const rack = await client.racks.create({ name: "ni-device-test" });
  const create = async (name = "Dev1"): Promise<ni.device.Device> =>
    await client.ni.devices.create({
      rack: rack.key,
      name,
      resourceName: id.create(),
      model: "PXIe-4300",
    });

  describe("create", () => {
    it("should apply a dispatch sent right after the create", async () => {
      const key = uuid.create();
      const created = client.ni.devices.create(
        {
          key,
          rack: rack.key,
          name: "Dev1",
          resourceName: id.create(),
          model: "PXIe-4300",
        },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.ni.devices.dispatch(
        key,
        ni.device.set({ path: ["name"], value: "Right after" }),
      );
      await created;
      await renamed;
      expect((await client.ni.devices.retrieve({ key })).name).toBe("Right after");
    });

    it("should mint a key and store the device", async () => {
      const d = await create();
      expect(d.key).not.toBe("");
      expect(d.identifier).toBeUndefined();
      const retrieved = await client.ni.devices.retrieve({ key: d.key });
      expect(retrieved).toEqual(d);
    });

    it("should create several devices", async () => {
      const devices = await client.ni.devices.create([
        { rack: rack.key, name: "A", resourceName: id.create(), model: "USB-6001" },
        { rack: rack.key, name: "B", resourceName: id.create(), model: "USB-6001" },
      ]);
      expect(devices.map((d) => d.name)).toEqual(["A", "B"]);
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
      name: "Optimistic",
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
      const d = await create();
      await other.ni.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      await client.ni.devices.update(d.key, configuration("Cached"));
      await expect
        .poll(async () => (await other.ni.devices.retrieve({ key: d.key })).name)
        .toBe("Cached");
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

  describe("update", () => {
    it("should write the configuration group", async () => {
      const d = await create();
      const stored = await client.ni.devices.update(d.key, {
        group: "configuration",
        name: "Renamed",
        identifier: "dev",
        analogInput: { channels: {} },
        analogOutput: {},
        counterInput: {},
        digitalInput: {},
        digitalOutput: {},
      });
      const retrieved = await client.ni.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.identifier).toBe("dev");
      expect(retrieved.model).toBe(d.model);
      expect(stored).toEqual(retrieved);
    });

    it("should write the identity group and keep the configuration", async () => {
      const d = await create();
      const serial = id.create();
      const stored = await client.ni.devices.update(d.key, {
        group: "identity",
        rack: rack.key,
        serial,
        resourceName: d.resourceName,
        model: "PXIe-4302",
        alias: "PXI1Slot2",
      });
      const retrieved = await client.ni.devices.retrieve({ key: d.key });
      expect(retrieved.serial).toBe(serial);
      expect(retrieved.alias).toBe("PXI1Slot2");
      expect(retrieved.model).toBe("PXIe-4302");
      expect(retrieved.name).toBe(d.name);
      expect(stored).toEqual(retrieved);
    });
  });

  describe("update errors", () => {
    it("should throw a NotFoundError for a missing device", async () => {
      await expect(
        client.ni.devices.update(uuid.create(), configuration("Missing")),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("dispatch", () => {
    it("should rename and keep the other fields", async () => {
      const d = await create();
      await client.ni.devices.rename(d.key, "Renamed");
      const retrieved = await client.ni.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.resourceName).toBe(d.resourceName);
    });

    it("should keep edits to different fields from separate dispatches", async () => {
      const d = await create();
      await client.ni.devices.dispatch(
        d.key,
        ni.device.set({ path: ["name"], value: "Renamed" }),
      );
      await client.ni.devices.dispatch(
        d.key,
        ni.device.set({ path: ["model"], value: "Rev B" }),
      );
      const retrieved = await client.ni.devices.retrieve({ key: d.key });
      expect(retrieved.name).toBe("Renamed");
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

    it("should resolve once the Core stores the actions, with no retrieve", async () => {
      const d = await create();
      await client.ni.devices.retrieve({ key: d.key });
      const send = spyOnSend(client);
      await client.ni.devices.dispatch(
        d.key,
        ni.device.set({ path: ["name"], value: "Stored" }),
      );
      send.mockRestore();
      expect(requestsTo(send, "/ni/device/retrieve")).toEqual([]);
      expect(expectLive(client.ni.devices.watch(d.key).getCached()).name).toBe(
        "Stored",
      );
    });

    it("should clear a cached chassis from an identity update without one", async () => {
      const chassis = await client.ni.chassis.create({
        rack: rack.key,
        name: "PXI1",
        resourceName: id.create(),
        model: "PXIe-1083",
      });
      const d = await client.ni.devices.create({
        rack: rack.key,
        name: "Dev1",
        resourceName: id.create(),
        model: "PXIe-4300",
        chassis: chassis.key,
      });
      await other.ni.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      expect(expectLive(other.ni.devices.watch(d.key).getCached()).chassis).toBe(
        chassis.key,
      );
      const send = spyOnSend(other);
      const serial = id.create();
      await client.ni.devices.update(d.key, {
        group: "identity",
        rack: rack.key,
        serial,
        resourceName: d.resourceName,
        model: d.model,
        alias: d.alias,
      });
      await expect
        .poll(() => expectLive(other.ni.devices.watch(d.key).getCached()).serial)
        .toBe(serial);
      send.mockRestore();
      expect(
        expectLive(other.ni.devices.watch(d.key).getCached()).chassis,
      ).toBeUndefined();
      expect(requestsTo(send, "/ni/device/retrieve")).toEqual([]);
    });

    it("should keep the last of several dispatches after the echoes arrive", async () => {
      const d = await create();
      await other.ni.devices.retrieve({ key: d.key });
      await client.ni.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      const rename = (value: string) => ni.device.set({ path: ["name"], value });
      await Promise.all([
        client.ni.devices.dispatch(d.key, rename("First")),
        client.ni.devices.dispatch(d.key, rename("Second")),
      ]);
      await expect
        .poll(() => expectLive(other.ni.devices.watch(d.key).getCached()).name)
        .toBe("Second");
      expect(expectLive(client.ni.devices.watch(d.key).getCached()).name).toBe(
        "Second",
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
      await client.ni.devices.update(d.key, configuration("Added"));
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
      const seen: string[] = [];
      const d = await create();
      await other.ni.devices.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      const stop = other.ni.devices.onSet((device) => seen.push(device.name));
      await client.ni.devices.update(d.key, configuration("Streamed"));
      await expect.poll(() => seen).toContain("Streamed");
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
      expect(
        await client.resources.search({ searchTerm: token, types: ["ni_device"] }),
      ).toHaveLength(1);
      const list = client.resources.watch({ searchTerm: token, types: ["ni_device"] });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.ni.devices.update(d.key, configuration(`${token} renamed`));
      const key = resource.idToString(ni.device.resourceID(d.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${token} renamed`);
    });
  });
});
