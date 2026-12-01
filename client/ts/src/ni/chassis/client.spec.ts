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

const gone = async (read: () => Promise<unknown>): Promise<boolean> =>
  await read().then(
    () => false,
    (e: unknown) => e instanceof NotFoundError,
  );

describe("NI chassis", async () => {
  await client.connect();
  await other.connect();
  const rack = await client.racks.create({ name: "ni-chassis-test" });
  const create = async (name = "PXI1"): Promise<ni.chassis.Chassis> =>
    await client.ni.chassis.create({
      rack: rack.key,
      name,
      resourceName: id.create(),
      model: "PXIe-1083",
    });

  describe("create", () => {
    it("should apply a dispatch sent right after the create", async () => {
      const key = uuid.create();
      const created = client.ni.chassis.create(
        {
          key,
          rack: rack.key,
          name: "PXI1",
          resourceName: id.create(),
          model: "PXIe-1083",
        },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.ni.chassis.dispatch(
        key,
        ni.chassis.set({ path: ["name"], value: "Right after" }),
      );
      await created;
      await renamed;
      expect((await client.ni.chassis.retrieve({ key })).name).toBe("Right after");
    });

    it("should mint a key and store the chassis", async () => {
      const c = await create();
      expect(c.key).not.toBe("");
      expect(await client.ni.chassis.retrieve({ key: c.key })).toEqual(c);
    });

    it("should create a chassis again after deleting it", async () => {
      const c = await create();
      await client.ni.chassis.delete(c.key);
      await client.ni.chassis.create(c);
      expect((await client.ni.chassis.retrieve({ key: c.key })).name).toBe(c.name);
    });

    it("should refuse a chassis whose key exists", async () => {
      const c = await create();
      const created = client.ni.chassis.create({ ...c, name: "Replaced" });
      await expect(created).rejects.toThrow(ValidationError);
      await expect(created).rejects.toThrow("already exists");
      const retrieved = await client.ni.chassis.retrieve({ key: c.key });
      expect(retrieved.name).toBe(c.name);
    });

    it("should add a created chassis to a watched search", async () => {
      const token = `nichassis${Math.random().toString(36).slice(2)}`;
      const list = client.ni.chassis.watch({ searchTerm: token });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      const c = await create(token);
      await expect
        .poll(() => list.getCached()?.records.map(({ key }) => key))
        .toContain(c.key);
    });

    it("should create several chassis", async () => {
      const chassis = await client.ni.chassis.create([
        { rack: rack.key, name: "A", resourceName: id.create(), model: "cDAQ-9178" },
        { rack: rack.key, name: "B", resourceName: id.create(), model: "cDAQ-9178" },
      ]);
      expect(chassis.map((c) => c.name)).toEqual(["A", "B"]);
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };
    const createNew = (): ni.chassis.New => ({
      key: uuid.create(),
      rack: rack.key,
      name: "Optimistic",
      resourceName: id.create(),
      model: "PXIe-1083",
    });

    it("should cache the chassis before the write commits", async () => {
      const c = createNew();
      let duringWrite: string | undefined;
      await client.ni.chassis.create(c, {
        onOptimistic: () => {
          duringWrite = expectLive(
            client.ni.chassis.watch(c.key ?? "").getCached(),
          ).name;
        },
      });
      expect(duringWrite).toEqual(c.name);
    });

    it("should drop the optimistic chassis when the write fails", async () => {
      const c = createNew();
      await expect(client.ni.chassis.create(c, { onOptimistic: fail })).rejects.toBe(
        WRITE_FAILED,
      );
      expect(client.ni.chassis.watch(c.key ?? "").getCached()).toBeUndefined();
    });

    it("should restore the previous chassis when a create fails", async () => {
      const c = await create();
      await expect(
        client.ni.chassis.create({ ...c, name: "Replacement" }, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.ni.chassis.watch(c.key).getCached()).name).toBe(c.name);
    });

    it("should restore the chassis when a delete fails", async () => {
      const c = await create();
      await expect(
        client.ni.chassis.delete(c.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect((await client.ni.chassis.retrieve({ key: c.key })).name).toBe(c.name);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the chassis", async () => {
      const c = await create();
      const retrieved = await client.ni.chassis.retrieve({
        key: c.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(ni.chassis.resourceID(c.key));
    });

    it("should include the status of a chassis the stream cached", async () => {
      const c = await create();
      await other.ni.chassis.retrieve({ key: c.key });
      await waitForStreamLive(other.connection);
      await client.ni.chassis.update(c.key, { group: "configuration", name: "Cached" });
      await expect
        .poll(async () => (await other.ni.chassis.retrieve({ key: c.key })).name)
        .toBe("Cached");
      const retrieved = await other.ni.chassis.retrieve({
        key: c.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(ni.chassis.resourceID(c.key));
    });

    it("should throw a NotFoundError for a missing chassis", async () => {
      await expect(client.ni.chassis.retrieve({ key: uuid.create() })).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should update the status of a cached chassis", async () => {
      const c = await create();
      const params = { key: c.key, includeStatus: true };
      onTestFinished(client.ni.chassis.watch(params).onChange(() => {}));
      await client.ni.chassis.retrieve(params);
      await client.statuses.set({
        owner: ni.chassis.resourceID(c.key),
        name: "",
        variant: "warning",
        message: "Chassis degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, chassis: c.key },
      });
      await expect
        .poll(() => {
          const cached = client.ni.chassis.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Chassis degraded");
    });

    it("should filter chassis by rack", async () => {
      const c = await create();
      const chassis = await client.ni.chassis.retrieve({ rack: rack.key });
      expect(chassis.map(({ key }) => key)).toContain(c.key);
    });
  });

  describe("update", () => {
    it("should write the configuration group", async () => {
      const c = await create();
      const stored = await client.ni.chassis.update(c.key, {
        group: "configuration",
        name: "Renamed",
      });
      const retrieved = await client.ni.chassis.retrieve({ key: c.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.model).toBe(c.model);
      expect(stored).toEqual(retrieved);
    });

    it("should write the identity group and keep the configuration", async () => {
      const c = await create("Kept");
      const stored = await client.ni.chassis.update(c.key, {
        group: "identity",
        rack: rack.key,
        serial: "01ABCDEF",
        resourceName: c.resourceName,
        model: "PXIe-1085",
      });
      const retrieved = await client.ni.chassis.retrieve({ key: c.key });
      expect(retrieved.serial).toBe("01ABCDEF");
      expect(retrieved.name).toBe("Kept");
      expect(stored).toEqual(retrieved);
    });
  });

  describe("update errors", () => {
    it("should throw a NotFoundError for a missing chassis", async () => {
      await expect(
        client.ni.chassis.update(uuid.create(), {
          group: "configuration",
          name: "Missing",
        }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("dispatch", () => {
    it("should roll the cache back when the Core rejects a dispatch", async () => {
      const c = await create();
      await client.ni.chassis.retrieve({ key: c.key });
      await expect(
        client.ni.chassis.dispatch(
          c.key,
          ni.chassis.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toThrow(/name/);
      expect(expectLive(client.ni.chassis.watch(c.key).getCached()).name).toBe(c.name);
    });

    it("should reject a set of the key before any send", async () => {
      const c = await create();
      await client.ni.chassis.retrieve({ key: c.key });
      const send = spyOnSend(client);
      await expect(
        client.ni.chassis.dispatch(
          c.key,
          ni.chassis.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow();
      send.mockRestore();
      expect(requestsTo(send, "/ni/chassis/dispatch")).toEqual([]);
    });

    it("should rename and keep the other fields", async () => {
      const d = await create();
      await client.ni.chassis.rename(d.key, "Renamed");
      const retrieved = await client.ni.chassis.retrieve({ key: d.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.resourceName).toBe(d.resourceName);
    });

    it("should keep edits to different fields from separate dispatches", async () => {
      const d = await create();
      await client.ni.chassis.dispatch(
        d.key,
        ni.chassis.set({ path: ["name"], value: "Renamed" }),
      );
      await client.ni.chassis.dispatch(
        d.key,
        ni.chassis.set({ path: ["model"], value: "Rev B" }),
      );
      const retrieved = await client.ni.chassis.retrieve({ key: d.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.model).toBe("Rev B");
      expect(retrieved.resourceName).toBe(d.resourceName);
    });

    it("should throw a NotFoundError for a missing chassis", async () => {
      await expect(
        client.ni.chassis.dispatch(
          uuid.create(),
          ni.chassis.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });

    it("should throw a NotFoundError for a missing chassis with no actions", async () => {
      await expect(client.ni.chassis.dispatch(uuid.create(), [])).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should resolve with no actions for an existing chassis", async () => {
      const d = await create();
      await expect(client.ni.chassis.dispatch(d.key, [])).resolves.toBeUndefined();
    });

    it("should resolve once the Core stores the actions, with no retrieve", async () => {
      const d = await create();
      await client.ni.chassis.retrieve({ key: d.key });
      const send = spyOnSend(client);
      await client.ni.chassis.dispatch(
        d.key,
        ni.chassis.set({ path: ["name"], value: "Stored" }),
      );
      send.mockRestore();
      expect(requestsTo(send, "/ni/chassis/retrieve")).toEqual([]);
      expect(expectLive(client.ni.chassis.watch(d.key).getCached()).name).toBe(
        "Stored",
      );
    });

    it("should keep the last of several dispatches after the echoes arrive", async () => {
      const d = await create();
      await other.ni.chassis.retrieve({ key: d.key });
      await client.ni.chassis.retrieve({ key: d.key });
      await waitForStreamLive(other.connection);
      const rename = (value: string) => ni.chassis.set({ path: ["name"], value });
      await Promise.all([
        client.ni.chassis.dispatch(d.key, rename("First")),
        client.ni.chassis.dispatch(d.key, rename("Second")),
      ]);
      await expect
        .poll(() => expectLive(other.ni.chassis.watch(d.key).getCached()).name)
        .toBe("Second");
      expect(expectLive(client.ni.chassis.watch(d.key).getCached()).name).toBe(
        "Second",
      );
    });
  });

  describe("delete", () => {
    it("should delete the chassis and the devices it holds", async () => {
      const c = await create();
      await waitForStreamLive(client.connection);
      const module = await client.ni.devices.create({
        rack: rack.key,
        name: "Module",
        resourceName: id.create(),
        model: "PXIe-4300",
        chassis: c.key,
      });
      await client.ni.chassis.delete(c.key);
      await expect(client.ni.chassis.retrieve({ key: c.key })).rejects.toThrow(
        NotFoundError,
      );
      await waitForStreamLive(client.connection);
      await expect
        .poll(
          async () =>
            await gone(
              async () => await client.ni.devices.retrieve({ key: module.key }),
            ),
        )
        .toBe(true);
    });
  });

  describe("cache", () => {
    it("should receive a chassis another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.ni.chassis.onSet((chassis) => seen.push(chassis.key));
      const c = await create();
      await expect.poll(() => seen).toContain(c.key);
      stop();
    });

    it("should receive a chassis another client updates", async () => {
      const c = await create();
      await other.ni.chassis.retrieve({ key: c.key });
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.ni.chassis.onSet((chassis) => seen.push(chassis.name));
      await client.ni.chassis.update(c.key, {
        group: "configuration",
        name: "Streamed",
      });
      await expect.poll(() => seen).toContain("Streamed");
      stop();
    });

    it("should drop a chassis another client deletes", async () => {
      const c = await create();
      await other.ni.chassis.retrieve({ key: c.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.ni.chassis.onDelete((key) => deleted.push(key));
      await client.ni.chassis.delete(c.key);
      await expect.poll(() => deleted).toContain(c.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a chassis in a subscribed search", async () => {
      const token = `nichassis${Math.random().toString(36).slice(2)}`;
      const c = await create(token);
      expect(
        await client.resources.search({ searchTerm: token, types: ["ni_chassis"] }),
      ).toHaveLength(1);
      const list = client.resources.watch({ searchTerm: token, types: ["ni_chassis"] });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.ni.chassis.update(c.key, {
        group: "configuration",
        name: `${token} renamed`,
      });
      const key = resource.idToString(ni.chassis.resourceID(c.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${token} renamed`);
    });

    it("should drop a deleted chassis from a subscribed search", async () => {
      const token = `nichassis${Math.random().toString(36).slice(2)}`;
      const c = await create(token);
      expect(
        await client.resources.search({ searchTerm: token, types: ["ni_chassis"] }),
      ).toHaveLength(1);
      const list = client.resources.watch({ searchTerm: token, types: ["ni_chassis"] });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      const key = resource.idToString(ni.chassis.resourceID(c.key));
      expect(list.getCached()?.records.map((r) => r.key)).toContain(key);
      await client.ni.chassis.delete(c.key);
      await expect
        .poll(() => list.getCached()?.records.map((r) => r.key))
        .not.toContain(key);
    });
  });
});
