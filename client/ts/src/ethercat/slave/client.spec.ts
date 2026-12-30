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

import { ethercat } from "@/ethercat";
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

const client = createTestClient();
const other = createTestClient();

describe("EtherCAT slave", async () => {
  await client.connect();
  await other.connect();
  const rack = await client.racks.create({ name: "ethercat-slave-test" });
  const createMaster = async (): Promise<ethercat.master.Master> =>
    await client.ethercat.masters.create({
      rack: rack.key,
      name: uniqueName("Bus"),
      interface: `s${Math.random().toString(36).slice(2, 12)}`,
    });
  const master = await createMaster();
  const createBase = () => ({
    rack: rack.key,
    name: uniqueName("EL3102"),
    vendorId: 2,
    productCode: 203304018,
    revision: 1,
    master: master.key,
  });
  const create = async (
    serial = 1,
    masterKey: ethercat.master.Key = master.key,
  ): Promise<ethercat.slave.Slave> =>
    await client.ethercat.slaves.create({
      rack: rack.key,
      name: uniqueName("EL3102"),
      serial,
      vendorId: 2,
      productCode: 203304018,
      revision: 1,
      master: masterKey,
    });

  describe("create", () => {
    it("should apply a dispatch sent right after the create", async () => {
      const name = uniqueName("Right after");
      const key = uuid.create();
      const created = client.ethercat.slaves.create(
        { ...createBase(), key, serial: 31 },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.ethercat.slaves.dispatch(
        key,
        ethercat.slave.set({ path: ["name"], value: name }),
      );
      await created;
      await renamed;
      expect((await client.ethercat.slaves.retrieve({ key })).name).toBe(name);
    });

    it("should mint a key and store the slave", async () => {
      const s = await create();
      const retrieved = await client.ethercat.slaves.retrieve({ key: s.key });
      expect(retrieved.master).toEqual(master.key);
      expect(retrieved.productCode).toEqual(203304018);
    });

    it("should create several slaves", async () => {
      const slaves = await client.ethercat.slaves.create([
        { ...createBase(), serial: 11 },
        { ...createBase(), serial: 12 },
      ]);
      expect(slaves.map(({ serial }) => serial)).toEqual([11, 12]);
    });

    it("should reject a slave whose master does not exist", async () => {
      const key = uuid.create();
      const missing = { ...createBase(), key, master: uuid.create() };
      await expect(client.ethercat.slaves.create(missing)).rejects.toThrow(
        /does not exist/,
      );
      expect(client.ethercat.slaves.watch(key).getCached()).toBeUndefined();
    });

    it("should refuse a slave whose key exists", async () => {
      const s = await create(13);
      await expect(
        client.ethercat.slaves.create({ ...s, name: "Replaced" }),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.ethercat.slaves.watch(s.key).getCached()).name).toBe(
        s.name,
      );
      expect((await client.ethercat.slaves.retrieve({ key: s.key })).name).toBe(s.name);
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should cache the slave before the write commits", async () => {
      const s = { ...createBase(), key: uuid.create(), serial: 21 };
      let duringWrite: string | undefined;
      await client.ethercat.slaves.create(s, {
        onOptimistic: () => {
          duringWrite = expectLive(
            client.ethercat.slaves.watch(s.key).getCached(),
          ).name;
        },
      });
      expect(duringWrite).toEqual(s.name);
    });

    it("should drop the optimistic slave when the write fails", async () => {
      const s = { ...createBase(), key: uuid.create(), serial: 22 };
      await expect(
        client.ethercat.slaves.create(s, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.ethercat.slaves.watch(s.key).getCached()).toBeUndefined();
    });

    it("should restore the previous slave when a create over its key fails", async () => {
      const s = await create(23);
      await expect(
        client.ethercat.slaves.create(
          { ...s, name: "Replacement" },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.ethercat.slaves.watch(s.key).getCached()).name).toBe(
        s.name,
      );
    });

    it("should restore the slave when a delete fails", async () => {
      const s = await create(24);
      await expect(
        client.ethercat.slaves.delete(s.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect((await client.ethercat.slaves.retrieve({ key: s.key })).name).toBe(s.name);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the slave", async () => {
      const s = await create();
      const retrieved = await client.ethercat.slaves.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(ethercat.slave.resourceID(s.key));
    });

    it("should throw a NotFoundError for a missing slave", async () => {
      await expect(
        client.ethercat.slaves.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });

    it("should update the status of a cached slave", async () => {
      const s = await create();
      const params = { key: s.key, includeStatus: true };
      onTestFinished(client.ethercat.slaves.watch(params).onChange(() => {}));
      await client.ethercat.slaves.retrieve(params);
      await client.statuses.set({
        owner: ethercat.slave.resourceID(s.key),
        name: "",
        variant: "warning",
        message: "Slave in safe operational",
        time: TimeStamp.now(),
        details: { rack: rack.key, slave: s.key },
      });
      await expect
        .poll(() => {
          const cached = client.ethercat.slaves.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Slave in safe operational");
    });

    it("should filter slaves by master", async () => {
      const second = await createMaster();
      const s = await create(1, second.key);
      await create(2);
      const slaves = await client.ethercat.slaves.retrieve({ master: second.key });
      expect(slaves.map(({ key }) => key)).toEqual([s.key]);
    });
  });

  describe("dispatch", () => {
    it("should set the settings that a scan reads", async () => {
      const s = await create();
      const settings = { device: [], channels: [] };
      await client.ethercat.slaves.dispatch(
        s.key,
        ethercat.slave.set({ path: ["settings"], value: settings }),
      );
      expect((await client.ethercat.slaves.retrieve({ key: s.key })).settings).toEqual(
        settings,
      );
    });

    it("should clear an optional field through a null set", async () => {
      const switchedAt = TimeStamp.now();
      const s = await client.ethercat.slaves.create({
        ...createBase(),
        serial: 1,
        switchedAt,
      });
      expect(s.switchedAt?.equals(switchedAt)).toBe(true);
      await client.ethercat.slaves.dispatch(
        s.key,
        ethercat.slave.set({ path: ["switched_at"], value: null }),
      );
      expect(
        expectLive(client.ethercat.slaves.watch(s.key).getCached()).switchedAt,
      ).toBeUndefined();
      expect(
        (await client.ethercat.slaves.retrieve({ key: s.key })).switchedAt,
      ).toBeUndefined();
    });

    it("should keep edits to different fields from separate dispatches", async () => {
      const name = uniqueName("Inlet");
      const s = await create();
      await client.ethercat.slaves.dispatch(
        s.key,
        ethercat.slave.set({ path: ["name"], value: name }),
      );
      await client.ethercat.slaves.dispatch(
        s.key,
        ethercat.slave.set({ path: ["disabled"], value: true }),
      );
      const retrieved = await client.ethercat.slaves.retrieve({ key: s.key });
      expect(retrieved.name).toBe(name);
      expect(retrieved.disabled).toBe(true);
      expect(retrieved.serial).toBe(s.serial);
    });

    it("should deliver a dispatch to another client's cache", async () => {
      const name = uniqueName("Remote");
      const created = await create();
      await other.ethercat.slaves.retrieve({ key: created.key });
      await waitForStreamLive(other.connection);
      await client.ethercat.slaves.dispatch(
        created.key,
        ethercat.slave.set({ path: ["name"], value: name }),
      );
      await expect
        .poll(
          async () => (await other.ethercat.slaves.retrieve({ key: created.key })).name,
        )
        .toBe(name);
    });

    it("should throw a ValidationError for an invalid result", async () => {
      const created = await create();
      await expect(
        client.ethercat.slaves.dispatch(
          created.key,
          ethercat.slave.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should throw a NotFoundError for a missing slave", async () => {
      await expect(
        client.ethercat.slaves.dispatch(
          uuid.create(),
          ethercat.slave.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("replace", () => {
    it("should move the hardware of the replacement and delete it", async () => {
      const [old, next] = [await create(11), await create(12)];
      await client.ethercat.slaves.replace(old.key, next.key);
      const replaced = await client.ethercat.slaves.retrieve({ key: old.key });
      expect(replaced.name).toBe(old.name);
      expect(replaced.serial).toBe(next.serial);
      await expect(client.ethercat.slaves.retrieve({ key: next.key })).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should reach another client", async () => {
      await waitForStreamLive(other.connection);
      const [old, next] = [await create(11), await create(12)];
      await other.ethercat.slaves.retrieve({ key: old.key });
      await client.ethercat.slaves.replace(old.key, next.key);
      await expect
        .poll(
          async () => (await other.ethercat.slaves.retrieve({ key: old.key })).serial,
        )
        .toBe(next.serial);
    });
  });

  describe("delete", () => {
    it("should delete the slave and keep its master", async () => {
      const s = await create();
      await client.ethercat.slaves.delete(s.key);
      await expect(client.ethercat.slaves.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
      expect((await client.ethercat.masters.retrieve({ key: master.key })).key).toEqual(
        master.key,
      );
    });
  });

  describe("cache", () => {
    it("should receive a slave another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.ethercat.slaves.onSet((s) => seen.push(s.key));
      const s = await create();
      await expect.poll(() => seen).toContain(s.key);
      stop();
    });

    it("should drop a slave another client deletes", async () => {
      const s = await create();
      await other.ethercat.slaves.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.ethercat.slaves.onDelete((key) => deleted.push(key));
      await client.ethercat.slaves.delete(s.key);
      await expect.poll(() => deleted).toContain(s.key);
      stop();
    });

    it("should drop the slaves of a master another client deletes", async () => {
      const m = await createMaster();
      const s = await create(1, m.key);
      await other.ethercat.slaves.retrieve({ key: s.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.ethercat.slaves.onDelete((key) => deleted.push(key));
      await client.ethercat.masters.delete(m.key);
      await expect.poll(() => deleted).toContain(s.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should drop a deleted slave from a subscribed search", async () => {
      const name = `s${Math.random().toString(36).slice(2, 12)}`;
      const s = await client.ethercat.slaves.create({
        ...createBase(),
        name,
        serial: 21,
      });
      const types: resource.Type[] = ["ethercat_slave"];
      const list = await subscribeSearch(client, { searchTerm: name, types });
      const key = resource.idToString(ethercat.slave.resourceID(s.key));
      expect(list.getCached()?.records.map((r) => r.key)).toContain(key);
      await client.ethercat.slaves.delete(s.key);
      await expect
        .poll(() => list.getCached()?.records.map((r) => r.key))
        .not.toContain(key);
    });
  });

  describe("project", () => {
    it("should move a slave into a project and back out", async () => {
      const { key } = await create();
      await expectProjectMove({ client, records: client.ethercat.slaves, key });
    });
  });
});
