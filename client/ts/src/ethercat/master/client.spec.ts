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
  expectGroupMove,
  expectLive,
  expectProjectMove,
  subscribeSearch,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const token = (): string => `m${Math.random().toString(36).slice(2, 12)}`;

describe("EtherCAT master", async () => {
  await client.connect();
  await other.connect();
  const rack = await client.racks.create({ name: "ethercat-master-test" });
  const create = async (name = uniqueName("Bus")): Promise<ethercat.master.Master> =>
    await client.ethercat.masters.create({ rack: rack.key, name, interface: token() });

  describe("create", () => {
    it("should apply a dispatch sent right after the create", async () => {
      const name = uniqueName("Right after");
      const key = uuid.create();
      const created = client.ethercat.masters.create(
        { key, rack: rack.key, name: uniqueName("Bus"), interface: token() },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.ethercat.masters.dispatch(
        key,
        ethercat.master.set({ path: ["name"], value: name }),
      );
      await created;
      await renamed;
      expect((await client.ethercat.masters.retrieve({ key })).name).toBe(name);
    });

    it("should mint a key and store the master", async () => {
      const m = await create();
      expect(m.key).not.toHaveLength(0);
      const retrieved = await client.ethercat.masters.retrieve({ key: m.key });
      expect(retrieved.interface).toEqual(m.interface);
      expect(retrieved.slaves).toEqual([]);
    });

    it("should create several masters", async () => {
      const [a, b] = [uniqueName("A"), uniqueName("B")];
      const masters = await client.ethercat.masters.create([
        { rack: rack.key, name: a, interface: token() },
        { rack: rack.key, name: b, interface: token() },
      ]);
      expect(masters.map(({ name }) => name)).toEqual([a, b]);
    });

    it("should refuse a master whose key exists", async () => {
      const m = await create();
      await expect(
        client.ethercat.masters.create({ ...m, name: "Replaced" }),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.ethercat.masters.watch(m.key).getCached()).name).toBe(
        m.name,
      );
      expect((await client.ethercat.masters.retrieve({ key: m.key })).name).toBe(
        m.name,
      );
    });

    it("should create a master again after deleting it", async () => {
      const m = await create();
      await client.ethercat.masters.delete(m.key);
      await client.ethercat.masters.create(m);
      expect((await client.ethercat.masters.retrieve({ key: m.key })).name).toBe(
        m.name,
      );
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };
    const createNew = (): ethercat.master.New => ({
      key: uuid.create(),
      rack: rack.key,
      name: uniqueName("Optimistic"),
      interface: token(),
    });

    it("should cache the master before the write commits", async () => {
      const m = createNew();
      let duringWrite: string | undefined;
      await client.ethercat.masters.create(m, {
        onOptimistic: () => {
          duringWrite = expectLive(
            client.ethercat.masters.watch(m.key ?? "").getCached(),
          ).name;
        },
      });
      expect(duringWrite).toEqual(m.name);
    });

    it("should drop the optimistic master when the write fails", async () => {
      const m = createNew();
      await expect(
        client.ethercat.masters.create(m, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.ethercat.masters.watch(m.key ?? "").getCached()).toBeUndefined();
    });

    it("should restore the previous master when a create over its key fails", async () => {
      const m = await create();
      await expect(
        client.ethercat.masters.create(
          { ...m, name: "Replacement" },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.ethercat.masters.watch(m.key).getCached()).name).toBe(
        m.name,
      );
    });

    it("should restore the master when a delete fails", async () => {
      const m = await create();
      await expect(
        client.ethercat.masters.delete(m.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect((await client.ethercat.masters.retrieve({ key: m.key })).name).toBe(
        m.name,
      );
    });
  });

  describe("retrieve", () => {
    it("should include the status of the master", async () => {
      const m = await create();
      const retrieved = await client.ethercat.masters.retrieve({
        key: m.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(ethercat.master.resourceID(m.key));
    });

    it("should throw a NotFoundError for a missing master", async () => {
      await expect(
        client.ethercat.masters.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });

    it("should update the status of a cached master", async () => {
      const m = await create();
      const params = { key: m.key, includeStatus: true };
      onTestFinished(client.ethercat.masters.watch(params).onChange(() => {}));
      await client.ethercat.masters.retrieve(params);
      await client.statuses.set({
        owner: ethercat.master.resourceID(m.key),
        name: "",
        variant: "warning",
        message: "Bus degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, master: m.key },
      });
      await expect
        .poll(() => {
          const cached = client.ethercat.masters.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Bus degraded");
    });

    it("should filter masters by rack", async () => {
      const m = await create();
      const masters = await client.ethercat.masters.retrieve({ rack: rack.key });
      expect(masters.map(({ key }) => key)).toContain(m.key);
    });
  });

  describe("dispatch", () => {
    it("should keep edits to different fields from separate dispatches", async () => {
      const name = uniqueName("Renamed");
      const m = await create();
      await client.ethercat.masters.dispatch(
        m.key,
        ethercat.master.set({ path: ["name"], value: name }),
      );
      await client.ethercat.masters.dispatch(
        m.key,
        ethercat.master.set({ path: ["network_name"], value: "Ethernet 2" }),
      );
      const retrieved = await client.ethercat.masters.retrieve({ key: m.key });
      expect(retrieved.name).toBe(name);
      expect(retrieved.networkName).toBe("Ethernet 2");
      expect(retrieved.interface).toBe(m.interface);
    });

    it("should write the bus order of the slaves", async () => {
      const m = await create();
      const order = [uuid.create(), uuid.create()];
      await client.ethercat.masters.dispatch(
        m.key,
        ethercat.master.set({ path: ["slaves"], value: order }),
      );
      expect((await client.ethercat.masters.retrieve({ key: m.key })).slaves).toEqual(
        order,
      );
    });

    it("should deliver a dispatch to another client's cache", async () => {
      const name = uniqueName("Remote");
      const created = await create();
      await other.ethercat.masters.retrieve({ key: created.key });
      await waitForStreamLive(other.connection);
      await client.ethercat.masters.dispatch(
        created.key,
        ethercat.master.set({ path: ["name"], value: name }),
      );
      await expect
        .poll(
          async () =>
            (await other.ethercat.masters.retrieve({ key: created.key })).name,
        )
        .toBe(name);
    });

    it("should throw a ValidationError for an invalid result", async () => {
      const created = await create();
      await expect(
        client.ethercat.masters.dispatch(
          created.key,
          ethercat.master.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should throw a NotFoundError for a missing master", async () => {
      await expect(
        client.ethercat.masters.dispatch(
          uuid.create(),
          ethercat.master.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the master", async () => {
      const m = await create();
      await client.ethercat.masters.delete(m.key);
      await expect(client.ethercat.masters.retrieve({ key: m.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a master another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.ethercat.masters.onSet((m) => seen.push(m.key));
      const m = await create();
      await expect.poll(() => seen).toContain(m.key);
      stop();
    });

    it("should drop a master another client deletes", async () => {
      const m = await create();
      await other.ethercat.masters.retrieve({ key: m.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.ethercat.masters.onDelete((key) => deleted.push(key));
      await client.ethercat.masters.delete(m.key);
      await expect.poll(() => deleted).toContain(m.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should drop a deleted master from a subscribed search", async () => {
      const name = token();
      const m = await create(name);
      const types: resource.Type[] = ["ethercat_master"];
      const list = await subscribeSearch(client, { searchTerm: name, types });
      const key = resource.idToString(ethercat.master.resourceID(m.key));
      expect(list.getCached()?.records.map((r) => r.key)).toContain(key);
      await client.ethercat.masters.delete(m.key);
      await expect
        .poll(() => list.getCached()?.records.map((r) => r.key))
        .not.toContain(key);
    });
  });

  describe("group", () => {
    it("should move a master into a group of its rack and back out", async () => {
      const { key } = await create();
      await expectGroupMove({
        client,
        rack: rack.key,
        records: client.ethercat.masters,
        key,
        id: ethercat.master.resourceID(key),
      });
    });
  });

  describe("project", () => {
    it("should move a master into a project and back out", async () => {
      const { key } = await create();
      await expectProjectMove({ client, records: client.ethercat.masters, key });
    });
  });
});
