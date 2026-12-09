// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  caseconv,
  id,
  record,
  sleep,
  TimeSpan,
  TimeStamp,
  unique,
} from "@synnaxlabs/x";
import { beforeAll, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { device } from "@/device";
import { NotFoundError, ValidationError } from "@/index";
import { query } from "@/query";
import { rack } from "@/rack";
import { status } from "@/status";
import {
  countRequests,
  createTestClient,
  expectLive,
  holdResponses,
  RECONCILE_RETRY,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

describe("Device", async () => {
  const testRack = await client.racks.create({ name: "test" });
  describe("onSet", () => {
    const create = async () =>
      await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key: id.create(),
        name: "on-set",
        make: "ni",
        model: "dog",
        properties: {},
      });

    it("should give a device from another client the stream origin", async () => {
      const fresh = createTestClient();
      await fresh.connect();
      await waitForStreamLive(fresh.connection);
      const seen: Array<[string, query.SetOrigin, boolean]> = [];
      const stop = fresh.devices.onSet((d, origin, added) =>
        seen.push([d.key, origin, added]),
      );
      const d = await create();
      await expect.poll(() => seen).toContainEqual([d.key, "stream", true]);
      stop();
    });

    it("should not mark a stream set of a cached device as added", async () => {
      const d = await create();
      const fresh = createTestClient();
      await fresh.devices.retrieve({ key: d.key });
      await waitForStreamLive(fresh.connection);
      const seen: Array<[query.SetOrigin, boolean]> = [];
      // Other spec files create devices on the same Core at the same time.
      const stop = fresh.devices.onSet((device, origin, added) => {
        if (device.key === d.key) seen.push([origin, added]);
      });
      await client.devices.rename(d.key, "renamed");
      await expect.poll(() => seen).toContainEqual(["stream", false]);
      expect(seen.some(([, added]) => added)).toBe(false);
      stop();
    });

    it("should report a device that a fetch reads with the fetch origin", async () => {
      const d = await create();
      const fresh = createTestClient();
      const seen: Array<[string, query.SetOrigin]> = [];
      const stop = fresh.devices.onSet((dev, origin) => seen.push([dev.key, origin]));
      await fresh.devices.retrieve({ key: d.key });
      expect(seen).toEqual([[d.key, "fetch"]]);
      stop();
    });

    it("should report a rename by this client with the local origin", async () => {
      const d = await create();
      const seen: query.SetOrigin[] = [];
      const stop = client.devices.onSet((device, origin) => {
        if (device.key === d.key) seen.push(origin);
      });
      await client.devices.rename(d.key, "renamed");
      expect(seen[0]).toBe("local");
      stop();
    });
  });

  describe("create", () => {
    it("should create a device on a rack", async () => {
      const key = id.create();
      const d = await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key,
        name: "test",
        make: "ni",
        model: "dog",
        properties: { cat: "dog" },
      });
      expect(d.key).toEqual(key);
      expect(d.name).toBe("test");
      expect(d.make).toBe("ni");
    });
    it("should create a device with a custom status", async () => {
      const key = id.create();
      const customStatus: device.Status = {
        key: "",
        name: "",
        variant: "success",
        message: "Custom device status",
        description: "Device is connected",
        time: TimeStamp.now(),
        labels: [],
        details: { rack: 0, connected: true },
      };
      const d = await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key,
        name: "device-with-status",
        make: "ni",
        model: "dog",
        properties: { cat: "dog" },
        status: customStatus,
      });
      expect(d.key).toEqual(key);
      const retrieved = await client.devices.retrieve({
        key: d.key,
        includeStatus: true,
      });
      expect(retrieved.status).toBeDefined();
      expect(retrieved.status?.variant).toBe("success");
      expect(retrieved.status?.message).toBe("Custom device status");
      expect(retrieved.status?.description).toBe("Device is connected");
      expect(retrieved.status?.owner).toEqual(device.resourceID(d.key));
    });
    it("should cache a device that another client creates without its status", async () => {
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      const key = id.create();
      await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key,
        name: "device-created-remotely",
        make: "ni",
        model: "dog",
        properties: { cat: "dog" },
        status: {
          key: "",
          name: "",
          variant: "success",
          message: "Remote device status",
          description: "Device is connected",
          time: TimeStamp.now(),
          labels: [],
          details: { rack: 0, connected: true },
        },
      });
      await expect
        .poll(() => query.isLive(local.devices.watch(key).getCached()))
        .toBe(true);
      const cached = expectLive(local.devices.watch(key).getCached());
      expect(cached.name).toBe("device-created-remotely");
      // A status-free list answers with the stored record as it is.
      const [listed] = expectLive(local.devices.watch([key]).getCached());
      expect(listed.name).toBe("device-created-remotely");
      expect("status" in listed).toBe(false);
      await expect
        .poll(() => local.devices.watch({ key, includeStatus: true }).getCached())
        .toMatchObject({ status: { message: "Remote device status" } });
    });
    it("should answer a cached status query for new devices", async () => {
      const local = createTestClient();
      await local.connect();
      const created = await local.devices.create(
        ["cached-status-1", "cached-status-2"].map((name) => ({
          key: id.create(),
          rack: testRack.key,
          location: "Dev1",
          name,
          make: "ni",
          model: "dog",
          properties: {},
        })),
      );
      created.forEach(({ key }) => {
        const cached = local.devices.watch({ key, includeStatus: true }).getCached();
        expect(expectLive(cached).status?.owner).toEqual(device.resourceID(key));
      });
    });
    it("should refuse a device whose key exists and keep its status", async () => {
      const { status: _, ...d } = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev1",
        name: "existing-key",
        make: "ni",
        model: "dog",
        properties: {},
      });
      await client.statuses.set(
        status.create<typeof device.statusDetailsZ>({
          owner: device.resourceID(d.key),
          variant: "success",
          message: "Device is running",
          details: { rack: d.rack, connected: true },
        }),
      );
      const create = client.devices.create({ ...d, name: "existing-key-again" });
      await expect(create).rejects.toThrow(ValidationError);
      await expect(create).rejects.toThrow(`device ${d.key} already exists`);
      const retrieved = await createTestClient().devices.retrieve({
        key: d.key,
        includeStatus: true,
      });
      expect(retrieved.name).toBe("existing-key");
      expect(retrieved.status?.message).toBe("Device is running");
    });
  });

  describe("dispatch", () => {
    it("should keep the stored status when the device is edited", async () => {
      const key = id.create();
      await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key,
        name: "edited",
        make: "ni",
        model: "dog",
        properties: {},
      });
      await client.statuses.set<typeof device.statusDetailsZ>({
        owner: device.resourceID(key),
        name: "edited",
        variant: "success",
        message: "Device connected",
        time: TimeStamp.now(),
        details: { rack: testRack.key },
      });
      await client.devices.dispatch(
        key,
        device.set({ path: ["location"], value: "Dev2" }),
      );
      const retrieved = await createTestClient().devices.retrieve({
        key,
        includeStatus: true,
      });
      expect(retrieved.location).toBe("Dev2");
      expect(retrieved.status?.message).toBe("Device connected");
    });
  });

  describe("optimistic create", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    const createNew = (): device.New => ({
      key: id.create(),
      rack: testRack.key,
      location: "Dev1",
      name: "optimistic",
      make: "ni",
      model: "dog",
      properties: { cat: "dog" },
    });

    it("should cache the device before the write commits", async () => {
      const dev = createNew();
      let duringWrite: query.Cached<device.Device> | undefined;
      await client.devices.create(dev, undefined, {
        onOptimistic: () => {
          duringWrite = client.devices.watch(dev.key).getCached();
        },
      });
      expect(expectLive(duringWrite).name).toEqual(dev.name);
    });

    it("should cache every device of a batch before the write commits", async () => {
      const first = createNew();
      const second = createNew();
      let duringWrite: Array<query.Cached<device.Device> | undefined> = [];
      await client.devices.create([first, second], undefined, {
        onOptimistic: () => {
          duringWrite = [first, second].map(({ key }) =>
            client.devices.watch(key).getCached(),
          );
        },
      });
      expect(duringWrite.map((d) => expectLive(d).key)).toEqual([
        first.key,
        second.key,
      ]);
    });

    it("should drop the optimistic device when the write fails", async () => {
      const dev = createNew();
      await expect(
        client.devices.create(dev, undefined, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.devices.watch(dev.key).getCached()).toBeUndefined();
    });

    it("should restore the previous device when the write fails", async () => {
      const dev = createNew();
      const created = await client.devices.create(dev);
      await expect(
        client.devices.create({ ...dev, name: "replacement" }, undefined, {
          onOptimistic: fail,
        }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.devices.watch(dev.key).getCached()).name).toEqual(
        created.name,
      );
    });

    it("should apply a rename sent before the create resolves", async () => {
      const dev = createNew();
      const created = client.devices.create(dev, undefined, {
        onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)),
      });
      const renamed = client.devices.rename(dev.key, "right after");
      await created;
      await renamed;
      expect((await client.devices.retrieve(dev.key)).name).toEqual("right after");
    });
  });

  it("should keep the properties of a device without schemas as given", async () => {
    const properties = {
      rate: 10,
      state_index_channel: 234,
      input_channels: { port_1: 34214 },
      output_channels: [{ port_2: 232 }],
    };
    const d = await client.devices.create({
      key: id.create(),
      rack: testRack.key,
      location: "Dev1",
      name: "test",
      make: "ni",
      model: "dog",
      properties,
    });
    const retrieved = await client.devices.retrieve(d.key);
    expect(retrieved.key).toEqual(d.key);
    expect(retrieved.properties).toEqual(properties);
  });

  describe("schemas", () => {
    const SCHEMAS = {
      properties: z.object({
        baudRate: z.number(),
        read: caseconv.preserveKeys(
          z.record(
            z.string(),
            z.object({
              channels: caseconv.preserveKeys(z.record(z.string(), z.number())),
            }),
          ),
        ),
      }),
      make: z.string(),
      model: z.string(),
    };
    const properties = {
      baudRate: 9600,
      read: { "entry_1#message": { channels: { "/flow_rate": 8 } } },
    };
    const stored = {
      baud_rate: 9600,
      read: { "entry_1#message": { channels: { "/flow_rate": 8 } } },
    };
    const create = async () =>
      await client.devices.create(
        {
          key: id.create(),
          rack: testRack.key,
          location: "Dev1",
          name: "typed",
          make: "typed",
          model: "typed",
          properties,
        },
        SCHEMAS,
      );

    it("should cache the properties in the form that the Core stores them in", async () => {
      const d = await create();
      expect(d.properties).toEqual(properties);
      const cached = expectLive(client.devices.watch(d.key).getCached());
      expect(cached.properties).toEqual(stored);
      expect((await createTestClient().devices.retrieve(d.key)).properties).toEqual(
        stored,
      );
    });

    it("should cache a typed create of another client in the form that the Core stores it in", async () => {
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      const d = await create();
      await expect
        .poll(() => query.isLive(local.devices.watch(d.key).getCached()))
        .toBe(true);
      const cached = expectLive(local.devices.watch(d.key).getCached());
      expect(cached.properties).toEqual(stored);
    });

    it("should retrieve the properties with their keys kept", async () => {
      const d = await create();
      const retrieved = await createTestClient().devices.retrieve({
        key: d.key,
        schemas: SCHEMAS,
      });
      expect(retrieved.properties).toEqual(properties);
    });

    it("should decode a cached device with schemas", async () => {
      const d = await create();
      const cached = expectLive(client.devices.watch(d.key).getCached());
      expect(device.decode(cached, SCHEMAS).properties).toEqual(properties);
    });
  });

  describe("rename", () => {
    const createDevice = async (name: string) =>
      await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key: id.create(),
        name,
        make: "ni",
        model: "dog",
        properties: { cat: "dog" },
      });
    it("should keep a rename that lands before an older fetch", async () => {
      const d = await createDevice(`device-${id.create()}`);
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      await local.devices.retrieve(d.key);
      const { responded, release } = holdResponses(local, "/device/retrieve");
      const fetching = local.devices.retrieve({ name: [d.name] });
      await responded;
      const name = `device-renamed-${id.create()}`;
      await client.devices.rename(d.key, name);
      await expect
        .poll(() => expectLive(local.devices.watch(d.key).getCached()).name)
        .toBe(name);
      release();
      await fetching;
      expect(expectLive(local.devices.watch(d.key).getCached()).name).toBe(name);
    });
    it("should rename a device and keep its properties", async () => {
      const d = await createDevice("device-rename");
      await client.devices.rename(d.key, "device-renamed");
      const retrieved = await createTestClient().devices.retrieve(d.key);
      expect(retrieved.name).toBe("device-renamed");
      expect(retrieved.properties).toEqual({ cat: "dog" });
      expect(retrieved.make).toBe("ni");
      expect(retrieved.rack).toBe(testRack.key);
    });
    it("should update the cache of another client", async () => {
      const remote = createTestClient();
      const d = await createDevice("device-rename-remote");
      expect((await client.devices.retrieve(d.key)).name).toBe("device-rename-remote");
      const name = `device-renamed-${id.create()}`;
      await waitForStreamLive(client.connection);
      await remote.devices.rename(d.key, name);
      await expect
        .poll(async () => (await client.devices.retrieve(d.key)).name)
        .toBe(name);
    });
    it("should reject an empty name", async () => {
      const d = await createDevice("device-rename-empty");
      await expect(client.devices.rename(d.key, "")).rejects.toThrow();
      expect((await createTestClient().devices.retrieve(d.key)).name).toBe(
        "device-rename-empty",
      );
    });
  });

  describe("dispatch", () => {
    it("should apply the action to the device", async () => {
      const d = await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key: id.create(),
        name: "device-dispatch",
        make: "ni",
        model: "dog",
        properties: {},
      });
      await client.devices.dispatch(
        d.key,
        device.set({ path: ["location"], value: "Dev2" }),
      );
      const stored = await createTestClient().devices.retrieve(d.key);
      expect(stored.location).toBe("Dev2");
    });

    it("should reject a queued dispatch that needs a refused one", async () => {
      const d = await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key: id.create(),
        name: "device-dispatch-queue",
        make: "ni",
        model: "dog",
        properties: { x: 1 },
      });
      const refused = client.devices.dispatch(d.key, [
        device.set({ path: ["name"], value: "" }),
        device.set({ path: ["properties", "x"], value: {} }),
      ]);
      const nested = client.devices.dispatch(
        d.key,
        device.set({ path: ["properties", "x", "y"], value: 2 }),
      );
      await expect(refused).rejects.toThrow("name: required");
      await expect(nested).rejects.toThrow(
        "[properties, x]: the value is not an object or a list",
      );
      await client.devices.dispatch(
        d.key,
        device.set({ path: ["location"], value: "Dev2" }),
      );
      expect((await createTestClient().devices.retrieve(d.key)).location).toBe("Dev2");
    });

    it("should hold a set inside the properties in the cache", async () => {
      const d = await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key: id.create(),
        name: "device-dispatch-properties",
        make: "ni",
        model: "dog",
        properties: { read_index: 1, identifier: "dev" },
      });
      await client.devices.dispatch(d.key, [
        device.set({ path: ["configured"], value: true }),
        device.set({ path: ["properties", "read_index"], value: 2 }),
        device.set({ path: ["properties", "write_state"], value: { state_index: 3 } }),
      ]);
      const properties = {
        read_index: 2,
        identifier: "dev",
        write_state: { state_index: 3 },
      };
      const cached = expectLive(client.devices.watch(d.key).getCached());
      expect(cached.configured).toBe(true);
      expect(cached.properties).toEqual(properties);
      const stored = await createTestClient().devices.retrieve(d.key);
      expect(stored.properties).toEqual(properties);
    });

    it("should move a device under a parent on another rack and out of its group", async () => {
      const other = await client.racks.create({ name: "other" });
      const g = await client.groups.create({
        name: `group-${id.create()}`,
        parent: rack.resourceID(testRack.key),
      });
      const d = await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key: id.create(),
        name: "device-dispatch-rack",
        make: "ni",
        model: "dog",
        properties: {},
      });
      const parent = await client.devices.create({
        rack: other.key,
        location: "Dev0",
        key: id.create(),
        name: "device-dispatch-parent",
        make: "ni",
        model: "dog",
        properties: {},
      });
      await client.batch.send(client.devices.setGroupRequest(d.key, g.key));
      expect((await client.devices.retrieve(d.key)).group).toEqual(g.key);
      await client.devices.dispatch(
        d.key,
        device.setRack({ rack: other.key, parent: parent.key }),
      );
      const cached = expectLive(client.devices.watch(d.key).getCached());
      expect(cached.rack).toEqual(other.key);
      expect(cached.parent).toEqual(parent.key);
      expect(cached.group).toBeUndefined();
      const stored = await createTestClient().devices.retrieve(d.key);
      expect(stored.rack).toEqual(other.key);
      expect(stored.parent).toEqual(parent.key);
      expect(stored.group).toBeUndefined();
    });
  });

  describe("retrieve", () => {
    it(
      "coalesces concurrent single retrieves into one request",
      { retry: RECONCILE_RETRY },
      async () => {
        const created = await Promise.all(
          [id.create(), id.create()].map(
            async (key) =>
              await client.devices.create({
                key,
                rack: testRack.key,
                location: `coalesce_${key}`,
                name: `coalesce-${key}`,
                make: "ni",
                model: "dog",
                properties: {},
              }),
          ),
        );
        const local = createTestClient();
        const count = await countRequests(local);
        const res = await Promise.all(
          created.map(async ({ key }) => await local.devices.retrieve(key)),
        );
        expect(res.map(({ key }) => key)).toEqual(created.map(({ key }) => key));
        expect(count.to("/device/retrieve")).toHaveLength(1);
      },
    );

    it("does not reject concurrent retrieves when a key in the window is missing", async () => {
      const d = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "isolation",
        name: "isolation",
        make: "ni",
        model: "dog",
        properties: {},
      });
      const local = createTestClient();
      await local.connect();
      const [ok, missing] = await Promise.allSettled([
        local.devices.retrieve(d.key),
        local.devices.retrieve(`missing-${id.create()}`),
      ]);
      expect(ok.status).toEqual("fulfilled");
      expect(missing.status).toEqual("rejected");
      if (missing.status === "rejected")
        expect(NotFoundError.matches(missing.reason)).toBe(true);
    });

    it("should retrieve the devices a device holds", async () => {
      const { key: rack } = await client.racks.create({ name: `nest-${id.create()}` });
      const make = (name: string, parent?: device.Key): device.New => ({
        key: id.create(),
        rack,
        location: name,
        name,
        make: "ni",
        model: "dog",
        properties: {},
        parent,
      });
      const chassis = await client.devices.create(make("chassis"));
      const module = await client.devices.create(make("module", chassis.key));
      expect(module.parent).toEqual(chassis.key);
      const held = await client.devices.retrieve({ parents: [chassis.key] });
      expect(held.map(({ key }) => key)).toEqual([module.key]);
      const top = await client.devices.retrieve({ rack, nested: false });
      expect(top.map(({ key }) => key)).toEqual([chassis.key]);
    });

    it("should retrieve a device by its key", async () => {
      const d = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev1",
        name: "test",
        make: "ni",
        model: "dog",
        properties: { cat: "dog" },
      });
      const retrieved = await client.devices.retrieve(d.key);
      expect(retrieved.key).toBe(d.key);
      expect(retrieved.name).toBe("test");
      expect(retrieved.make).toBe("ni");
    });

    it("should retrieve multiple devices by their keys", async () => {
      const d1 = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev1",
        name: "test1",
        make: "ni",
        model: "dog",
        properties: { cat: "dog" },
      });
      const d2 = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev2",
        name: "test2",
        make: "ni",
        model: "dog",
        properties: { cat: "dog" },
      });
      const retrieved = await client.devices.retrieve({ key: [d1.key, d2.key] });
      expect(retrieved.length).toBe(2);
      expect(retrieved[0].key).toBe(d1.key);
      expect(retrieved[1].key).toBe(d2.key);
    });

    it("should retrieve devices by a key list in key order", async () => {
      const [d1, d2] = await client.devices.create(
        ["Dev1", "Dev2"].map((location) => ({
          key: id.create(),
          rack: testRack.key,
          location,
          name: location,
          make: "ni",
          model: "dog",
          properties: {},
        })),
      );
      const retrieved = await client.devices.retrieve([d2.key, d1.key]);
      expect(retrieved.map(({ key }) => key)).toEqual([d2.key, d1.key]);
    });

    it("should throw a NotFoundError for a missing key in a key list", async () => {
      const d = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev1",
        name: "test",
        make: "ni",
        model: "dog",
        properties: {},
      });
      const missing = id.create();
      await expect(client.devices.retrieve([d.key, missing])).rejects.toThrow(
        new NotFoundError(`device with key ${missing} not found`),
      );
    });

    it("should return one device for a plain key beside other fields", async () => {
      const d = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev1",
        name: "test",
        make: "ni",
        model: "dog",
        properties: {},
      });
      const retrieved: device.Device = await client.devices.retrieve({
        key: d.key,
        make: "ni",
      });
      expect(retrieved.key).toEqual(d.key);
      await expect(
        client.devices.retrieve({ key: d.key, make: "labjack" }),
      ).rejects.toThrow(NotFoundError);
    });

    it("should treat a missing key as a non-match", async () => {
      const d = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev1",
        name: "present",
        make: "ni",
        model: "dog",
        properties: {},
      });
      const retrieved = await createTestClient().devices.retrieve({
        key: [d.key, id.create()],
      });
      expect(retrieved.map(({ key }) => key)).toEqual([d.key]);
    });

    describe("status", () => {
      it("should not include status by default", async () => {
        // A cold client: cached answers carry status whenever one is already
        // in the cache, so absence is only deterministic with nothing cached.
        const cold = createTestClient();
        const d = await cold.devices.create({
          key: id.create(),
          rack: testRack.key,
          location: "Dev1",
          name: "state_test1",
          make: "ni",
          model: "dog",
          properties: { cat: "dog" },
        });

        const retrieved = await cold.devices.retrieve(d.key);
        expect(retrieved.status).toBeUndefined();
      });

      it("should include status when includeStatus is true", async () => {
        const d = await client.devices.create({
          key: id.create(),
          rack: testRack.key,
          location: "Dev1",
          name: "state_test2",
          make: "ni",
          model: "dog",
          properties: { cat: "dog" },
        });

        await expect
          .poll(async () => {
            const { status } = await client.devices.retrieve({
              key: d.key,
              includeStatus: true,
            });
            return status != null;
          })
          .toBe(true);
      });

      describe("device cached without a status", () => {
        const createNew = (name: string): device.New => ({
          key: id.create(),
          rack: testRack.key,
          location: "Dev1",
          name,
          make: "ni",
          model: "dog",
          properties: {},
        });

        it("should fetch the status after a status-free list read", async () => {
          const d = await client.devices.create(createNew("status-free-read"));
          const local = createTestClient();
          // A filter on more than the key reads past the table, so no status comes.
          await local.devices.retrieve({
            where: { key: { in: [d.key] }, rack: { eq: testRack.key } },
          });
          const params = { key: d.key, includeStatus: true };
          expect(local.devices.watch(params).getCached()).toBeUndefined();
          const retrieved = await local.devices.retrieve(params);
          expect(retrieved.status?.owner).toEqual(device.resourceID(d.key));
        });

        it("should fetch the status after a device arrives on the stream", async () => {
          // A rack of its own, as a rack outage writes its devices' statuses.
          const { key: rack } = await client.racks.create({ name: "stream-cached" });
          const d = { ...createNew("stream-cached"), rack };
          await client.devices.create(d);
          const local = createTestClient();
          const stop = local.devices
            .watch({ where: { key: { in: [d.key] }, rack: { eq: rack } } })
            .onChange(() => {});
          await waitForStreamLive(local.connection);
          try {
            // An edit to properties writes no status and fetches nothing.
            await client.devices.dispatch(
              d.key,
              device.set({ path: ["properties", "edited"], value: true }),
            );
            await expect
              .poll(() => {
                const cached = local.devices.watch(d.key).getCached();
                return query.isLive(cached) ? cached.properties.edited : undefined;
              })
              .toBe(true);
            const params = { key: d.key, includeStatus: true };
            expect(local.devices.watch(params).getCached()).toBeUndefined();
            const retrieved = await local.devices.retrieve(params);
            expect(retrieved.status?.owner).toEqual(device.resourceID(d.key));
          } finally {
            stop();
          }
        });

        it("should fetch the status for a subscriber with no fetch", async () => {
          const d = await client.devices.create(createNew("subscribed"));
          const local = createTestClient();
          await local.devices.retrieve(d.key);
          const seen: (device.Status | undefined)[] = [];
          const stop = local.devices
            .watch({ key: d.key, includeStatus: true })
            .onChange((cached) => {
              if (query.isLive(cached)) seen.push(cached.status);
            });
          try {
            await expect
              .poll(() => seen.at(-1)?.owner)
              .toEqual(device.resourceID(d.key));
            expect(seen.every((st) => st != null)).toBe(true);
          } finally {
            stop();
          }
        });

        it("should keep the answer of a fetch that found no status", async () => {
          // A rack of its own, as the outage of the shared rack writes the status back.
          const { key: rack } = await client.racks.create({ name: "no-status-row" });
          const d = await client.devices.create({
            ...createNew("no-status-row"),
            rack,
          });
          const [st] = await client.statuses.retrieve({
            owners: [device.resourceID(d.key)],
          });
          await client.statuses.delete(st.key);
          const local = createTestClient();
          await local.devices.retrieve(d.key);
          const params = { key: d.key, includeStatus: true };
          const retrieved = await local.devices.retrieve(params);
          expect(retrieved.status).toBeUndefined();
          const cached = local.devices.watch(params).getCached();
          expect(expectLive(cached).key).toBe(d.key);
          expect(expectLive(cached).status).toBeUndefined();
        });

        it("should answer a status-free query from the cache", async () => {
          const d = await client.devices.create(createNew("status-free-query"));
          const local = createTestClient();
          await local.devices.retrieve(d.key);
          expect(expectLive(local.devices.watch(d.key).getCached()).key).toBe(d.key);
        });
      });

      it(
        "should fetch the statuses of several devices in one request",
        { retry: RECONCILE_RETRY },
        async () => {
          const devices = await Promise.all(
            ["batched_1", "batched_2", "batched_3"].map(
              async (name) =>
                await client.devices.create({
                  key: id.create(),
                  rack: testRack.key,
                  location: "Dev1",
                  name,
                  make: "ni",
                  model: "dog",
                  properties: {},
                }),
            ),
          );
          const local = createTestClient();
          const count = await countRequests(local);
          const retrieved = await Promise.all(
            devices.map(
              async ({ key }) =>
                await local.devices.retrieve({ key, includeStatus: true }),
            ),
          );
          expect(retrieved.map((d) => d.status?.owner)).toEqual(
            devices.map(({ key }) => device.resourceID(key)),
          );
          expect(count.to("/device/retrieve")).toHaveLength(1);
        },
      );

      it("should include status for multiple devices", async () => {
        const d1 = await client.devices.create({
          key: id.create(),
          rack: testRack.key,
          location: "Dev1",
          name: "state_test3",
          make: "ni",
          model: "dog",
          properties: { cat: "dog" },
        });

        const d2 = await client.devices.create({
          key: id.create(),
          rack: testRack.key,
          location: "Dev2",
          name: "state_test4",
          make: "ni",
          model: "dog",
          properties: { cat: "dog" },
        });

        await expect
          .poll(async () => {
            const retrievedDevices = await client.devices.retrieve({
              key: [d1.key, d2.key],
              includeStatus: true,
            });
            if (retrievedDevices.length !== 2) return false;
            return retrievedDevices.every(({ status }) => status !== undefined);
          })
          .toBe(true);
      });

      it("should handle state with type-safe details", async () => {
        const key = id.create();
        await client.devices.create({
          key,
          rack: testRack.key,
          location: "Dev1",
          name: "state_test5",
          make: "ni",
          model: "dog",
          properties: { cat: "dog" },
        });

        await expect
          .poll(async () => {
            const retrieved = await client.devices.retrieve({
              key,
              includeStatus: true,
            });
            return (
              retrieved.status !== undefined &&
              retrieved.status.variant === "disabled" &&
              retrieved.status.owner?.key === key
            );
          })
          .toBe(true);
      });
    });

    describe("request object format", () => {
      const testDevices: Array<{
        key: string;
        name: string;
        make: string;
        model: string;
        location: string;
      }> = [];

      beforeAll(async () => {
        const deviceConfigs = [
          { name: "sensor1", make: "ni", model: "pxi-6281", location: "Lab1" },
          { name: "sensor2", make: "ni", model: "pxi-6284", location: "Lab2" },
          { name: "actuator1", make: "labjack", model: "t7", location: "Lab1" },
          { name: "actuator2", make: "labjack", model: "t4", location: "Lab3" },
          { name: "controller", make: "opc", model: "server", location: "Lab2" },
        ];

        for (const config of deviceConfigs) {
          const key = id.create();
          await client.devices.create({
            key,
            rack: testRack.key,
            location: config.location,
            name: config.name,
            make: config.make,
            model: config.model,
            properties: { test: true },
          });
          testDevices.push({ key, ...config });
        }
      });

      it("should retrieve devices by names", async () => {
        const result = await client.devices.retrieve({
          name: ["sensor1", "actuator1"],
        });
        expect(result.length).toBeGreaterThanOrEqual(2);
        expect(unique.unique(result.map((d) => d.name).sort())).toEqual([
          "actuator1",
          "sensor1",
        ]);
      });

      it("should retrieve devices by makes", async () => {
        const result = await client.devices.retrieve({ make: "ni" });
        expect(result.length).toBeGreaterThanOrEqual(2);
        expect(result.every((d) => d.make === "ni")).toBe(true);
      });

      it("should retrieve devices by models", async () => {
        const result = await client.devices.retrieve({ model: ["pxi-6281", "t7"] });
        expect(result.length).toBeGreaterThanOrEqual(2);
        expect(unique.unique(result.map((d) => d.model).sort())).toEqual([
          "pxi-6281",
          "t7",
        ]);
      });

      it("should retrieve devices by locations", async () => {
        const result = await client.devices.retrieve({ location: "Lab1" });
        expect(result.length).toBeGreaterThanOrEqual(2);
        expect(result.every((d) => d.location === "Lab1")).toBe(true);
      });

      it("should retrieve devices by racks", async () => {
        const result = await client.devices.retrieve({ rack: testRack.key });
        expect(result.length).toBeGreaterThanOrEqual(5);
        expect(result.every((d) => d.rack === testRack.key)).toBe(true);
      });

      it("should retrieve devices by search term", async () => {
        const sensor1 = testDevices.find((d) => d.name === "sensor1")!;
        const result = await client.devices.retrieve({ searchTerm: "sensor1" });
        expect(result.find((d) => d.key === sensor1.key)).toMatchObject({
          name: "sensor1",
          key: sensor1.key,
        });
      });

      it("should page with a limit and a cursor", async () => {
        const firstPage = await client.devices.retrieve({
          rack: testRack.key,
          limit: 2,
        });
        expect(firstPage).toHaveLength(2);

        const secondPage = await client.devices.retrieve({
          rack: testRack.key,
          limit: 2,
          after: { key: firstPage[1].key },
        });
        expect(secondPage).toHaveLength(2);

        const firstPageKeys = firstPage.map((d) => d.key);
        const secondPageKeys = secondPage.map((d) => d.key);
        expect(firstPageKeys.every((key) => !secondPageKeys.includes(key))).toBe(true);
      });

      it("should support combined filters", async () => {
        const result = await client.devices.retrieve({
          make: "ni",
          location: ["Lab1", "Lab2"],
          includeStatus: true,
        });
        expect(result.length).toBeGreaterThanOrEqual(1);
        expect(
          result.every((d) => d.make === "ni" && ["Lab1", "Lab2"].includes(d.location)),
        ).toBe(true);

        await expect
          .poll(async () => {
            const devices = await client.devices.retrieve({
              make: "ni",
              location: ["Lab1", "Lab2"],
              includeStatus: true,
            });
            return devices.every((d) => d.status !== undefined);
          })
          .toBe(true);
      });
    });

    describe("with schemas", () => {
      const schemas = {
        properties: z.object({
          rate: z.number(),
          channels: z.array(z.string()),
        }),
        make: z.string(),
        model: z.string(),
      };

      it("should create and retrieve with typed properties", async () => {
        const d = await client.devices.create(
          {
            key: id.create(),
            rack: testRack.key,
            location: "Dev1",
            name: "typed-device",
            make: "ni",
            model: "pxi-6281",
            properties: { rate: 1000, channels: ["ai0", "ai1"] },
          },
          schemas,
        );
        expect(d.properties.rate).toBe(1000);
        expect(d.properties.channels).toEqual(["ai0", "ai1"]);

        const retrieved = await client.devices.retrieve({
          key: d.key,
          schemas,
        });
        expect(retrieved.properties.rate).toBe(1000);
        expect(retrieved.properties.channels).toEqual(["ai0", "ai1"]);
      });

      it("should keep an edit of a retrieved device out of the cache", async () => {
        const d = await client.devices.create(
          {
            key: id.create(),
            rack: testRack.key,
            location: "Dev1",
            name: "edited-device",
            make: "ni",
            model: "pxi",
            properties: { rate: 100, channels: ["ai0"] },
          },
          schemas,
        );
        // A client that has not cached the device stores the record it fetches.
        const local = createTestClient();
        await local.connect();
        const retrieved = await local.devices.retrieve({ key: d.key, schemas });
        retrieved.properties.rate = 200;
        retrieved.properties.channels.push("ai1");
        const cached = expectLive(local.devices.watch({ key: d.key }).getCached());
        expect(cached.properties).toEqual({ rate: 100, channels: ["ai0"] });
      });

      it("should retrieve devices by a flat filter with schemas", async () => {
        const location = `flat-${id.create()}`;
        const d = await client.devices.create(
          {
            key: id.create(),
            rack: testRack.key,
            location,
            name: "flat-schema",
            make: "ni",
            model: "pxi",
            properties: { rate: 100, channels: ["ch1"] },
          },
          schemas,
        );
        const retrieved = await client.devices.retrieve({
          location,
          make: "ni",
          schemas,
        });
        expect(retrieved.map(({ key }) => key)).toEqual([d.key]);
        expect(retrieved[0].properties.rate).toBe(100);
      });

      it("should return one device for a key list that sets one", async () => {
        const d = await client.devices.create(
          {
            key: id.create(),
            rack: testRack.key,
            location: "Dev1",
            name: "one-option",
            make: "ni",
            model: "pxi",
            properties: { rate: 200, channels: [] },
          },
          schemas,
        );
        const retrieved = await client.devices.retrieve({
          key: [d.key],
          one: true,
          schemas,
        });
        expect(retrieved.properties.rate).toBe(200);
      });

      it("should return one device for a plain key beside other fields", async () => {
        const d = await client.devices.create(
          {
            key: id.create(),
            rack: testRack.key,
            location: "Dev1",
            name: "one-schema",
            make: "ni",
            model: "pxi",
            properties: { rate: 100, channels: ["ch1"] },
          },
          schemas,
        );
        const retrieved = await client.devices.retrieve({
          key: d.key,
          make: "ni",
          schemas,
        });
        expect(retrieved.properties.rate).toBe(100);
        await expect(
          client.devices.retrieve({ key: d.key, make: "labjack", schemas }),
        ).rejects.toThrow(NotFoundError);
      });

      it("should create and retrieve with typed make and model", async () => {
        const makeModelSchemas = {
          properties: record.unknownZ(),
          make: z.literal("labjack"),
          model: z.enum(["t7", "t4", "t8"]),
        };

        const d = await client.devices.create(
          {
            key: id.create(),
            rack: testRack.key,
            location: "Dev1",
            name: "typed-make-model",
            make: "labjack",
            model: "t7",
            properties: {},
          },
          makeModelSchemas,
        );
        expect(d.make).toBe("labjack");
        expect(d.model).toBe("t7");
      });

      it("should retrieve multiple devices with schemas", async () => {
        const d1 = await client.devices.create(
          {
            key: id.create(),
            rack: testRack.key,
            location: "Dev1",
            name: "schema-multi-1",
            make: "ni",
            model: "pxi",
            properties: { rate: 100, channels: ["ch1"] },
          },
          schemas,
        );
        const d2 = await client.devices.create(
          {
            key: id.create(),
            rack: testRack.key,
            location: "Dev2",
            name: "schema-multi-2",
            make: "ni",
            model: "pxi",
            properties: { rate: 200, channels: ["ch2", "ch3"] },
          },
          schemas,
        );

        const retrieved = await client.devices.retrieve({
          key: [d1.key, d2.key],
          schemas,
        });
        expect(retrieved).toHaveLength(2);
        expect(retrieved[0].properties.rate).toBe(100);
        expect(retrieved[1].properties.rate).toBe(200);
      });
    });
  });

  describe("onChange", () => {
    it("merges status updates into a subscribed single query", async () => {
      const key = id.create();
      await client.devices.create({
        key,
        rack: testRack.key,
        location: "Dev1",
        name: "status-single",
        make: "ni",
        model: "dog",
        properties: {},
      });
      const params = { key, includeStatus: true };
      const off = client.devices.watch(params).onChange(vi.fn());
      try {
        await client.devices.retrieve(params);
        await client.statuses.set({
          owner: device.resourceID(key),
          name: "",
          variant: "warning",
          message: "device degraded",
          time: TimeStamp.now(),
          details: { rack: testRack.key },
        });
        await expect
          .poll(() => {
            const cached = client.devices.watch(params).getCached();
            if (!query.isLive(cached)) return undefined;
            return cached.status?.message;
          })
          .toBe("device degraded");
      } finally {
        off();
      }
    });

    it("merges status updates into a subscribed request query", async () => {
      const make = id.create();
      const dev = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev1",
        name: "status-request",
        make,
        model: "dog",
        properties: {},
      });
      const list = client.devices.watch({
        where: { make: { eq: make } },
        includeStatus: true,
      });
      const off = list.onChange(vi.fn());
      try {
        await list.retrieve();
        await client.statuses.set({
          owner: device.resourceID(dev.key),
          name: "",
          variant: "error",
          message: "device has issues",
          time: TimeStamp.now(),
          details: { rack: testRack.key },
        });
        await expect
          .poll(() => {
            const records = list.getCached()?.records;
            return records?.find((d) => d.key === dev.key)?.status?.message;
          })
          .toBe("device has issues");
      } finally {
        off();
      }
    });
  });

  describe("getCached", () => {
    it("returns undefined for an unfetched filter query", async () => {
      const make = id.create();
      const d1 = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev1",
        name: "cached-filter-1",
        make,
        model: "dog",
        properties: {},
      });
      const d2 = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev2",
        name: "cached-filter-2",
        make: "other",
        model: "dog",
        properties: {},
      });
      await client.devices.retrieve({ key: [d1.key, d2.key] });
      // Fetched records in the store do not answer a filter query that was
      // never fetched itself.
      expect(client.devices.watch({ make }).getCached()).toBeUndefined();
    });

    it("returns undefined for unfetched server-computed query shapes", async () => {
      const make = id.create();
      const dev = await client.devices.create({
        key: id.create(),
        rack: testRack.key,
        location: "Dev1",
        name: "cached-no-approx",
        make,
        model: "dog",
        properties: {},
      });
      await client.devices.retrieve({ key: [dev.key] });
      expect(client.devices.watch({ make, limit: 1 }).getCached()).toBeUndefined();
      expect(client.devices.watch({ searchTerm: make }).getCached()).toBeUndefined();
    });
  });

  describe("cache", () => {
    it("should report a device that another client deletes", async () => {
      const created = await client.devices.create({
        rack: testRack.key,
        location: "Dev1",
        key: id.create(),
        name: "on-delete",
        make: "ni",
        model: "dog",
        properties: {},
      });
      const other = createTestClient();
      await other.devices.retrieve({ key: created.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.devices.onDelete((key) => deleted.push(key));
      await client.devices.delete(created.key);
      await expect.poll(() => deleted).toContain(created.key);
      stop();
    });
  });
});
