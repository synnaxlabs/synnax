// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { control, DataType, id, sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { assert, beforeAll, describe, expect, it, test, vi } from "vitest";

import { channel } from "@/channel";
import { NotFoundError, PathError, ValidationError } from "@/index";
import { query } from "@/query";
import {
  countRequests,
  createProxiedTestClient,
  createTestClient,
  expectDeleted,
  expectLive,
  FAST_RETRY,
  holdRequests,
  RECONCILE_RETRY,
  requestsTo,
  retrievesOf,
  spyOnSend,
  waitForCacheCurrent,
  waitForStreamLive,
} from "@/testutil";

const quiet = (): void => {};

const client = createTestClient();
const remote = createTestClient();

describe("Channel", () => {
  describe("create", () => {
    test("create one", async () => {
      const name = id.create();
      const channel = await client.channels.create({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      expect(channel.name).toEqual(name);
      expect(channel.leaseholder).toEqual(1);
      expect(channel.virtual).toBe(true);
      expect(channel.dataType).toEqual(DataType.FLOAT32);
    });

    test("leaves builtIn to the Core", async () => {
      const crude: channel.New = {
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        // @ts-expect-error - only the Core sets builtIn.
        builtIn: true,
      };
      const ch = await client.channels.create(crude);
      expect(ch.builtIn).toBe(false);
    });

    test("create calculated", async () => {
      const chOneName = id.create();
      let chOne = new channel.Channel({
        name: chOneName,
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      chOne = await client.channels.create(chOne);
      let calculatedCH = new channel.Channel({
        name: id.create(),
        virtual: true,
        dataType: DataType.FLOAT32,
        expression: `return ${chOne.name} * 2`,
      });
      calculatedCH = await client.channels.create(calculatedCH);
      expect(calculatedCH.key).not.toEqual(0);
      expect(calculatedCH.virtual).toEqual(true);
      expect(calculatedCH.expression).toEqual(`return ${chOneName} * 2`);
    });

    test("create calculated channel with constant expression", async () => {
      // Calculated channels can now have constant expressions that don't
      // reference other channels
      const calculatedCH = await client.channels.create({
        name: id.create(),
        virtual: true,
        dataType: DataType.FLOAT32,
        expression: `return 2`,
      });
      expect(calculatedCH.virtual).toEqual(true);
      expect(calculatedCH.expression).toEqual(`return 2`);
    });

    test("create index and indexed pair", async () => {
      const one = await client.channels.create({
        name: id.create(),
        isIndex: true,
        dataType: DataType.TIMESTAMP,
      });
      expect(one.key).not.toEqual(0);
      const two = await client.channels.create({
        name: id.create(),
        index: one.key,
        dataType: DataType.FLOAT32,
      });
      expect(two.key).not.toEqual(0);
    });

    test("create bool channel", async () => {
      const idx = await client.channels.create({
        name: id.create(),
        isIndex: true,
        dataType: DataType.TIMESTAMP,
      });
      const ch = await client.channels.create({
        name: id.create(),
        index: idx.key,
        dataType: DataType.BOOLEAN,
      });
      expect(ch.dataType.equals(DataType.BOOLEAN)).toBe(true);
      const retrieved = await client.channels.retrieve(ch.key);
      expect(retrieved.dataType.equals(DataType.BOOLEAN)).toBe(true);
    });

    test("create many", async () => {
      const names = [id.create(), id.create()];
      const channels = await client.channels.create([
        { name: names[0], leaseholder: 1, virtual: true, dataType: DataType.FLOAT32 },
        { name: names[1], leaseholder: 1, virtual: true, dataType: DataType.FLOAT32 },
      ]);
      expect(channels.length).toEqual(2);
      expect(channels[0].name).toEqual(names[0]);
      expect(channels[1].name).toEqual(names[1]);
    });

    test("create instances of channels", async () => {
      const timeIndexChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });

      const sensorOne = new channel.Channel({
        name: id.create(),
        dataType: DataType.FLOAT32,
        index: timeIndexChannel.key,
      });

      const sensorTwo = new channel.Channel({
        name: id.create(),
        dataType: DataType.FLOAT32,
        index: timeIndexChannel.key,
      });

      const sensorThree = new channel.Channel({
        name: id.create(),
        dataType: DataType.FLOAT32,
        index: timeIndexChannel.key,
      });
      await client.channels.create([sensorOne, sensorTwo, sensorThree]);
    });

    describe("virtual", () => {
      it("should create a virtual channel", async () => {
        const channel = await client.channels.create({
          name: id.create(),
          dataType: DataType.JSON,
          virtual: true,
        });
        expect(channel.virtual).toEqual(true);
        const retrieved = await client.channels.retrieve(channel.key);
        expect(retrieved.virtual).toBe(true);
      });
    });

    describe("retrieveIfNameExists", () => {
      it("should retrieve the existing channel when it exists", async () => {
        const name = id.create();
        const channel = await client.channels.create({
          name,
          leaseholder: 1,
          virtual: true,
          dataType: DataType.FLOAT32,
        });
        const channelTwo = await client.channels.create(
          { name, leaseholder: 1, virtual: true, dataType: DataType.FLOAT32 },
          { retrieveIfNameExists: true },
        );
        expect(channelTwo.key).toEqual(channel.key);
      });
      it("should create a new channel when it does not exist", async () => {
        const channel = await client.channels.create({
          name: id.create(),
          leaseholder: 1,
          virtual: true,
          dataType: DataType.FLOAT32,
        });
        const channelTwo = await client.channels.create(
          {
            name: id.create(),
            leaseholder: 1,
            virtual: true,
            dataType: DataType.FLOAT32,
          },
          { retrieveIfNameExists: true },
        );
        expect(channelTwo.key).not.toEqual(channel.key);
      });
      it("should retrieve and create the correct channels when creating many", async () => {
        const name = id.create();
        const channel = await client.channels.create({
          name,
          leaseholder: 1,
          virtual: true,
          dataType: DataType.FLOAT32,
        });
        const channelTwo = await client.channels.create(
          [
            { name, leaseholder: 1, virtual: true, dataType: DataType.FLOAT32 },
            {
              name: id.create(),
              leaseholder: 1,
              virtual: true,
              dataType: DataType.FLOAT32,
            },
          ],
          { retrieveIfNameExists: true },
        );
        expect(channelTwo.length).toEqual(2);
        expect(channelTwo[0].key).toEqual(channel.key);
        expect(channelTwo[1].key).not.toEqual(channel.key);
      });
      it("should not create a duplicate channel with the same name", async () => {
        const name = id.create();
        const props = {
          name,
          leaseholder: 1,
          virtual: true,
          dataType: DataType.FLOAT32,
        };
        const channel = await client.channels.create(props);
        await client.channels.create(props, { retrieveIfNameExists: true });
        const retrieved = await client.channels.retrieve({
          where: { name: { eq: name } },
        });
        expect(retrieved.map((c) => c.key)).toEqual([channel.key]);
      });
      it("should create one channel when creates of the same name run at once", async () => {
        const name = id.create();
        const props = {
          name,
          leaseholder: 1,
          virtual: true,
          dataType: DataType.FLOAT32,
        };
        const created = await Promise.all(
          Array.from({ length: 10 }, () =>
            client.channels.create(props, { retrieveIfNameExists: true }),
          ),
        );
        const keys = new Set(created.map((c) => c.key));
        expect(keys.size).toEqual(1);
        const retrieved = await client.channels.retrieve({
          where: { name: { eq: name } },
        });
        expect(retrieved.map((c) => c.key)).toEqual([...keys]);
      });
      it("should return the channels in the order they were passed", async () => {
        const name = id.create();
        const channel = await client.channels.create({
          name,
          leaseholder: 1,
          virtual: true,
          dataType: DataType.FLOAT32,
        });
        const newName = id.create();
        const created = await client.channels.create(
          [
            {
              name: newName,
              leaseholder: 1,
              virtual: true,
              dataType: DataType.FLOAT32,
            },
            { name, leaseholder: 1, virtual: true, dataType: DataType.FLOAT32 },
          ],
          { retrieveIfNameExists: true },
        );
        expect(created.map((c) => c.name)).toEqual([newName, name]);
        expect(created[1].key).toEqual(channel.key);
      });
    });
  });

  describe("retrieve", () => {
    test("retrieve by key", async () => {
      const channel = await client.channels.create({
        name: id.create(),
        leaseholder: 1,
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      const retrieved = await client.channels.retrieve(channel.key);
      expect(retrieved.name).toEqual(channel.name);
      expect(retrieved.leaseholder).toEqual(1);
      expect(retrieved.virtual).toEqual(true);
      expect(retrieved.dataType).toEqual(DataType.FLOAT32);
    });
    test("retrieve by key - not found", async () => {
      await expect(
        async () => await client.channels.retrieve("1-1000"),
      ).rejects.toThrow(NotFoundError);
    });
    test("reject a condition whose operator is undefined", async () => {
      const name: string | undefined = undefined;
      await expect(
        client.channels.retrieve({ where: { name: { eq: name } } }),
      ).rejects.toThrow(
        new PathError(["where", "name"], new ValidationError("no operator set")),
      );
    });
    test("retrieve by name", async () => {
      const name = id.create();
      await client.channels.create({
        name,
        leaseholder: 1,
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      const retrieved = await client.channels.retrieve([name]);
      expect(retrieved.length).toBe(1);
      expect(retrieved[0].name).toEqual(name);
    });
    test("retrieve by a path as a value or a list", async () => {
      const folder = await client.groups.create({
        name: id.create(),
        scope: "channel",
      });
      const ch = await client.channels.create({
        name: id.create(),
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      await client.batch.send(client.channels.setGroupRequest(ch.key, folder.key));
      const path = `${folder.name}.${ch.name}`;
      for (const where of [{ path }, { path: [path] }])
        expect((await client.channels.retrieve(where)).map((c) => c.key)).toEqual([
          ch.key,
        ]);
    });
    test("retrieve by key - not found", async () => {
      await expect(
        async () => await client.channels.retrieve("1-1000"),
      ).rejects.toThrow(NotFoundError);
    });
    test("retrieve a channel in a folder by its path as one value", async () => {
      const { ch, path } = await createInFolder();
      expect((await client.channels.retrieve(path)).key).toEqual(ch.key);
    });
    test("refuse a name that only a channel in a folder holds, naming its path", async () => {
      const { ch, path } = await createInFolder();
      await expect(client.channels.retrieve(ch.name)).rejects.toThrow(
        new NotFoundError(`${ch.name} does not exist. Did you mean ${path}?`),
      );
    });
    test("retrieve a list of keys and paths, dropping a miss and a bare folder name", async () => {
      const { ch, path } = await createInFolder();
      const top = await createVirtual();
      const res = await client.channels.retrieve([
        path,
        top.name,
        ch.name,
        id.create(),
      ]);
      expect(res.map((c) => c.key).sort()).toEqual([ch.key, top.key].sort());
    });
    test("read a list member that holds only digits as a key", async () => {
      const top = await createVirtual();
      const res = await client.channels.retrieve([String(top.key), id.create()]);
      expect(res.map((c) => c.key)).toEqual([top.key]);
    });
    test("retrieve no channels for an empty array", async () => {
      await client.channels.create({
        name: id.create(),
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      expect(await client.channels.retrieve([])).toEqual([]);
    });
    test("retrieve by search term", async () => {
      const prefix = id.create();
      const names = [`${prefix}_1`, `${prefix}_2`];
      await client.channels.create(
        names.map((name) => ({ name, virtual: true, dataType: DataType.FLOAT32 })),
      );
      const results = await client.channels.retrieve({ searchTerm: prefix });
      expect(results.map((c) => c.name).sort()).toEqual(names);
    });
    test("retrieve by where", async () => {
      const prefix = `qry_${id.create()}`;
      const [a, , c] = await client.channels.create([
        { name: `${prefix}_a`, virtual: true, dataType: DataType.FLOAT32 },
        { name: `${prefix}_b`, virtual: true, dataType: DataType.FLOAT64 },
        { name: `${prefix}_c`, virtual: true, dataType: DataType.FLOAT32 },
      ]);
      const res = await client.channels.retrieve({
        where: { name: { regex: `^${prefix}` }, dataType: { eq: DataType.FLOAT32 } },
      });
      expect(res.map((ch) => ch.key).sort()).toEqual([a.key, c.key].sort());
    });
    test("retrieve by a flat filter", async () => {
      const prefix = `qry_${id.create()}`;
      const [a, , c] = await client.channels.create([
        { name: `${prefix}_a`, virtual: true, dataType: DataType.FLOAT32 },
        { name: `${prefix}_b`, virtual: true, dataType: DataType.FLOAT64 },
        { name: `${prefix}_c`, virtual: true, dataType: DataType.FLOAT32 },
      ]);
      const res = await client.channels.retrieve({
        name: { regex: `^${prefix}` },
        dataType: DataType.FLOAT32,
      });
      expect(res.map((ch) => ch.key).sort()).toEqual([a.key, c.key].sort());
    });
    test("match each name in a list exactly, never as a pattern", async () => {
      const prefix = `qry_${id.create()}`;
      const [a] = await client.channels.create([
        { name: `${prefix}_a`, virtual: true, dataType: DataType.FLOAT32 },
        { name: `${prefix}_b`, virtual: true, dataType: DataType.FLOAT32 },
      ]);
      const res = await client.channels.retrieve([a.name, `${prefix}_[ab]`]);
      expect(res.map((ch) => ch.key)).toEqual([a.key]);
    });
    test("retrieve virtual channels without calculated channels", async () => {
      const prefix = `qry_${id.create()}`;
      const virtual = await client.channels.create({
        name: `${prefix}_virtual`,
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      const where = {
        name: { in: [`${prefix}_virtual`, `${prefix}_calculated`] },
        virtual: true,
      };
      expect((await client.channels.retrieve({ where })).map((ch) => ch.key)).toEqual([
        virtual.key,
      ]);
      await client.channels.create({
        name: `${prefix}_calculated`,
        virtual: true,
        dataType: DataType.FLOAT32,
        expression: "return 1",
      });
      expect((await client.channels.retrieve({ where })).map((ch) => ch.key)).toEqual([
        virtual.key,
      ]);
    });
  });

  describe("countLimited", () => {
    it("should return the count from the Core", async () => {
      // Other spec files create and delete channels on the same Core at once, so the
      // exact count is pinned in the Core's specs.
      await client.channels.create({
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      expect(await client.channels.countLimited()).toBeGreaterThanOrEqual(1);
    });
  });

  describe("delete", async () => {
    test("delete by key", async () => {
      const channel = await client.channels.create({
        name: id.create(),
        leaseholder: 1,
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      await client.channels.delete(channel.key);
      await expect(
        async () => await client.channels.retrieve(channel.key),
      ).rejects.toThrow(NotFoundError);
    });
    test("delete by name", async () => {
      const channel = await client.channels.create({
        name: id.create(),
        leaseholder: 1,
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      await client.channels.delete([channel.name]);
      await expect(
        async () => await client.channels.retrieve(channel.key),
      ).rejects.toThrow(NotFoundError);
    });
    test("refuse a channel that a task config names", async () => {
      const channel = await client.channels.create({
        name: id.create(),
        leaseholder: 1,
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      const rack = await client.racks.create({ name: "test" });
      const device = await client.devices.create({
        key: id.create(),
        rack: rack.key,
        location: "127.0.0.1:502",
        name: "plc",
        make: "modbus",
        model: "modbus",
        properties: {},
      });
      const task = await rack.createTask({
        name: "read",
        type: "modbus_read",
        config: {
          device: device.key,
          channels: [{ type: "coil", key: "coil", channel: channel.key }],
        },
      });
      await expect(client.channels.delete(channel.key)).rejects.toThrow(
        new ValidationError(
          `cannot delete channel ${channel.name} because task ${task.name} uses it`,
        ),
      );
      await client.tasks.delete(task.key);
      await client.channels.delete(channel.key);
    });
    test("refuse an index that a data channel uses", async () => {
      const index = await client.channels.create({
        name: id.create(),
        leaseholder: 1,
        isIndex: true,
        dataType: DataType.TIMESTAMP,
      });
      const data = await client.channels.create({
        name: id.create(),
        leaseholder: 1,
        index: index.key,
        dataType: DataType.FLOAT32,
      });
      await expect(client.channels.delete(index.key)).rejects.toThrow(
        new ValidationError(
          `cannot delete channel ${index.name} because channel ${data.name} uses ` +
            "it as its index",
        ),
      );
      await client.channels.delete(data.key);
      await client.channels.delete(index.key);
    });
  });
  describe("rename", async () => {
    test("single rename", async () => {
      const channel = await client.channels.create({
        name: id.create(),
        leaseholder: 1,
        virtual: true,
        dataType: DataType.FLOAT32,
      });
      const newName = id.create();
      await client.channels.rename(channel.key, newName);
      const renamed = await client.channels.retrieve(channel.key);
      expect(renamed.name).toEqual(newName);
    });
    test("multiple rename", async () => {
      const names = [id.create(), id.create()];
      const channels = await client.channels.create([
        { name: names[0], leaseholder: 1, virtual: true, dataType: DataType.FLOAT32 },
        { name: names[1], leaseholder: 1, virtual: true, dataType: DataType.FLOAT32 },
      ]);
      // Retrieve channels here to ensure we check for cache invalidation
      const initial = await client.channels.retrieve(channels.map((c) => c.key));
      expect(initial[0].name).toEqual(names[0]);
      expect(initial[1].name).toEqual(names[1]);
      const newNames = [id.create(), id.create()];
      await client.channels.rename(
        channels.map((c) => c.key),
        newNames,
      );
      const renamed = await client.channels.retrieve(channels.map((c) => c.key));
      expect(renamed[0].name).toEqual(newNames[0]);
      expect(renamed[1].name).toEqual(newNames[1]);
    });
  });

  describe("setGroupRequest", () => {
    it("should move channels into a group and back out", async () => {
      const ch = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        virtual: true,
      });
      const g = await client.groups.create({ name: id.create(), scope: "channel" });
      await client.batch.send(client.channels.setGroupRequest(ch.key, g.key));
      expect((await client.channels.retrieve(ch.key)).group).toEqual(g.key);
      expect(
        (await client.channels.retrieve({ groups: [g.key] })).map((c) => c.key),
      ).toEqual([ch.key]);
      await client.batch.send(client.channels.setGroupRequest(ch.key, null));
      expect(await client.channels.retrieve({ groups: [g.key] })).toEqual([]);
    });
  });
  describe("dispatch", () => {
    it("should apply the actions to the channel", async () => {
      const ch = await client.channels.create({
        name: id.create(),
        dataType: "float32",
        virtual: true,
      });
      const g = await client.groups.create({ name: id.create(), scope: "channel" });
      const name = id.create();
      await client.channels.dispatch(ch.key, [
        channel.rename({ name }),
        channel.set({ path: ["group"], value: g.key }),
      ]);
      expect(await createTestClient().channels.retrieve(ch.key)).toMatchObject({
        name,
        group: g.key,
      });
    });

    it("should cache the channel as the Core holds it before it resolves", async () => {
      // A client with no change stream gets no echo of the dispatch.
      const unstreamed = createTestClient({ cache: false });
      const ch = await unstreamed.channels.create({
        name: id.create(),
        dataType: DataType.INT64,
        virtual: true,
        expression: "return 1",
      });
      await unstreamed.channels.dispatch(
        ch.key,
        channel.set({ path: ["expression"], value: "return 1.5" }),
      );
      const cached = unstreamed.channels.store.get(ch.key);
      expect(cached?.expression).toEqual("return 1.5");
      expect(cached?.dataType).toEqual(DataType.FLOAT64);
    });

    it("should keep the cached channel when the Core rejects the actions", async () => {
      const ch = await client.channels.create({
        name: id.create(),
        dataType: DataType.INT64,
        virtual: true,
        expression: "return 1",
      });
      const before = client.channels.store.get(ch.key);
      await expect(
        client.channels.dispatch(
          ch.key,
          channel.set({ path: ["expression"], value: "" }),
        ),
      ).rejects.toThrow("expression: required");
      expect(client.channels.store.get(ch.key)).toBe(before);
    });
  });
  describe("update calculations", () => {
    test("update virtual channel expression", async () => {
      const ch = await client.channels.create({
        name: id.create(),
        virtual: true,
        dataType: DataType.INT64,
        expression: "return 1",
      });
      await client.channels.dispatch(
        ch.key,
        channel.set({ path: ["expression"], value: "return 2" }),
      );
      const fresh = createTestClient();
      const channelsWithName = await fresh.channels.retrieve([ch.name]);
      expect(channelsWithName.length).toEqual(1);
      const retrieved = await fresh.channels.retrieve(ch.key);
      expect(retrieved.expression).toEqual("return 2");
    });

    test("update calculated channel name", async () => {
      const ch = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 1",
      });
      const name = id.create();
      await client.channels.rename(ch.key, name);
      const retrieved = await client.channels.retrieve(ch.key);
      expect(retrieved.name).toEqual(name);
      expect(retrieved.expression).toEqual("return 1");
    });
  });

  describe("payload", () => {
    it("keeps shared concurrency through a round trip", () => {
      const ch = new channel.Channel({
        name: "shared",
        dataType: DataType.FLOAT32,
        virtual: true,
        concurrency: control.Concurrency.shared,
      });
      expect(ch.payload.concurrency).toEqual(control.Concurrency.shared);
      expect(new channel.Channel(ch.payload).concurrency).toEqual(
        control.Concurrency.shared,
      );
    });
  });

  describe("constructor normalization", () => {
    it("fills the defaults omitted from a crude operation", () => {
      const [op] = new channel.Channel({
        name: "op",
        dataType: DataType.FLOAT32,
        operations: [{ type: "avg" }],
      }).operations;
      expect(op.resetChannel).toEqual(0);
      expect(op.duration).toEqual(TimeSpan.ZERO);
    });

    it("parses a crude status time into a TimeStamp", () => {
      const date = new Date("2026-08-10T00:00:00.000Z");
      const ch = new channel.Channel({
        name: "stat",
        dataType: DataType.FLOAT32,
        status: { variant: "error", message: "boom", time: date },
      });
      expect(ch.status?.time).toBeInstanceOf(TimeStamp);
      expect(ch.status?.time).toEqual(new TimeStamp(date));
    });

    it("throws when the status is malformed", () => {
      expect(
        () =>
          new channel.Channel({
            name: "bad",
            dataType: DataType.FLOAT32,
            status: { variant: "not_a_variant" } as never,
          }),
      ).toThrow();
    });
  });
});

const createVirtual = async (c = client) =>
  await c.channels.create({
    name: `qry_${id.create()}`,
    dataType: DataType.FLOAT32,
    virtual: true,
  });

/** Creates a virtual channel in a new folder, and returns it with its path. */
const createInFolder = async (c = client) => {
  const folder = await c.groups.create({ name: id.create(), scope: "channel" });
  const ch = await createVirtual(c);
  await c.batch.send(c.channels.setGroupRequest(ch.key, folder.key));
  return { ch, path: `${folder.name}.${ch.name}` };
};

describe("cached reads", () => {
  // Changes made while the stream is still opening are lost (epoch
  // reconciliation repairs them in production); open it up front so remote
  // writes in these specs are always observed.
  beforeAll(async () => await client.connect());

  describe("retrieve", () => {
    it("reflects remote changes on an unsubscribed repeat retrieve", async () => {
      const ch = await createVirtual();
      const first = await client.channels.retrieve(ch.key);
      expect(first.name).toEqual(ch.name);
      const renamed = `qry_renamed_${id.create()}`;
      await remote.channels.rename(ch.key, renamed);
      // Unsubscribed queries hold no frozen answer: repeat retrieves refetch
      // and converge on the remote change once it streams in.
      await expect
        .poll(async () => (await client.channels.retrieve(ch.key)).name)
        .toBe(renamed);
    });

    it("preserves key order across cached and fetched entries", async () => {
      const a = await createVirtual();
      const b = await createVirtual();
      await client.channels.retrieve(b.key);
      const res = await client.channels.retrieve([a.key, b.key]);
      expect(res.map((c) => c.key)).toEqual([a.key, b.key]);
    });

    // A plot panel resolves one channel per telemetry source in the same tick, so a
    // single retrieve that skips the record table costs one request per channel.
    it(
      "coalesces concurrent single retrieves into one request",
      { retry: RECONCILE_RETRY },
      async () => {
        const created = [await createVirtual(), await createVirtual()];
        const keys = created.map(({ key }) => key);
        const local = createTestClient();
        const count = await countRequests(local);
        const res = await Promise.all(
          keys.map(async (key) => await local.channels.retrieve(key)),
        );
        expect(res.map(({ key }) => key)).toEqual(keys);
        expect(retrievesOf(count, keys)).toHaveLength(1);
      },
    );

    it(
      "coalesces the status lookups of concurrent calculated retrieves",
      { retry: RECONCILE_RETRY },
      async () => {
        const source = await createVirtual();
        const created = await Promise.all([
          client.channels.create({
            name: `qry_${id.create()}`,
            dataType: DataType.FLOAT32,
            virtual: true,
            expression: `return ${source.name} * 2`,
          }),
          client.channels.create({
            name: `qry_${id.create()}`,
            dataType: DataType.FLOAT32,
            virtual: true,
            expression: `return ${source.name} + 1`,
          }),
        ]);
        const keys = created.map(({ key }) => key);
        const local = createTestClient();
        const count = await countRequests(local);
        const res = await Promise.all(
          keys.map(async (key) => await local.channels.retrieve(key)),
        );
        expect(res.map(({ key }) => key)).toEqual(keys);
        // One fetch of the channels, then one read of their statuses.
        const reads = retrievesOf(count, keys).map((req) =>
          channel.retrieveRequestZ.parse(req),
        );
        expect(reads.map(({ includeStatus }) => includeStatus === true)).toEqual([
          false,
          true,
        ]);
        expect(count.to("/status/retrieve")).toHaveLength(0);
      },
    );

    it("does not reject concurrent retrieves when a key in the window is missing", async () => {
      const ch = await createVirtual();
      const local = createTestClient();
      await local.connect();
      const [ok, missing] = await Promise.allSettled([
        local.channels.retrieve(ch.key),
        local.channels.retrieve(999999999),
      ]);
      expect(ok.status).toEqual("fulfilled");
      expect(missing.status).toEqual("rejected");
      if (missing.status === "rejected")
        expect(NotFoundError.matches(missing.reason)).toBe(true);
    });
  });

  describe("records written by create", () => {
    it("serves a key query straight from the record", async () => {
      const ch = await createVirtual();
      const cached = expectLive(client.channels.watch(ch.key).getCached());
      expect(cached.name).toEqual(ch.name);
    });

    it("answers a keys query without a fetch", { retry: RECONCILE_RETRY }, async () => {
      const ch = await createVirtual();
      const count = await countRequests(client);
      const res = await client.channels.retrieve({ key: [ch.key] });
      expect(res.map(({ key }) => key)).toEqual([ch.key]);
      expect(count.to("/channel/retrieve")).not.toContainEqual(
        expect.objectContaining({
          where: expect.objectContaining({ key: expect.anything() }),
        }),
      );
    });
  });

  describe("lookups", () => {
    it("should look up each key and path in order, a repeat included", async () => {
      const { ch, path } = await createInFolder();
      const top = await createVirtual();
      const found = await client.channels.lookUp([path, top.key, top.name, path]);
      expect(found.map((c) => c.key)).toEqual([ch.key, top.key, top.key, ch.key]);
    });

    it("should fail a lookup that finds no channel with the Core's hint", async () => {
      const { ch, path } = await createInFolder();
      await expect(client.channels.lookUp([ch.name])).rejects.toThrow(
        new NotFoundError(`${ch.name} does not exist. Did you mean ${path}?`),
      );
    });

    it(
      "should look up cached keys alone with no request to the Core",
      { retry: RECONCILE_RETRY },
      async () => {
        const created = [await createVirtual(), await createVirtual()];
        const local = createTestClient();
        await waitForCacheCurrent(local);
        await local.channels.retrieve(created.map(({ key }) => key));
        const count = await countRequests(local);
        const keys = [created[1].key, created[0].key, created[1].key];
        const found = await local.channels.lookUp(keys);
        expect(found.map(({ key }) => key)).toEqual(keys);
        expect(retrievesOf(count, keys)).toEqual([]);
      },
    );

    it("should return the path of a channel looked up by key alone when asked", async () => {
      const { ch, path } = await createInFolder();
      const [found] = await client.channels.lookUp([ch.key], { includePath: true });
      expect(found.path).toEqual(path);
    });

    it("should fail a lookup of keys alone that finds no channel", async () => {
      const ch = await createVirtual();
      await client.channels.delete(ch.key);
      await expect(client.channels.lookUp([ch.key])).rejects.toThrow(
        new NotFoundError(`channels not found matching [${ch.key}]`),
      );
    });

    it("should drop the unused index of a deleted calculated channel from the store", async () => {
      const calc = await client.channels.create({
        name: `qry_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 1",
      });
      expect(calc.index).not.toEqual(0);
      await client.channels.retrieve(calc.index);
      await client.channels.delete(calc.key);
      await expect(client.channels.retrieve(calc.index)).rejects.toThrow(NotFoundError);
    });

    it("should delete a channel in a folder by its path", async () => {
      const { ch, path } = await createInFolder();
      await client.channels.delete(path);
      await expect(client.channels.lookUp([ch.key])).rejects.toThrow(NotFoundError);
    });

    it("sends a cached name to the Core while the change stream is down", async () => {
      const { proxy, client: local } = await createProxiedTestClient({
        retry: FAST_RETRY,
        onRetry: quiet,
      });
      const ch = await createVirtual(local);
      await waitForStreamLive(local.connection);
      expect((await local.channels.lookUp([ch.name]))[0].key).toEqual(ch.key);
      await proxy.sever();
      // A change made while the stream is down never arrives, so the path can name
      // another channel by now.
      await expect.poll(() => local.connection.status.details.streamLive).toBe(false);
      await expect(local.channels.retrieve(ch.name)).rejects.toThrow();
      await expect(local.channels.retrieve([ch.name])).rejects.toThrow();
    }, 30000);

    it("sends an old path to the Core while the cache reconciles after the stream comes back", async () => {
      const folder = await client.groups.create({
        name: id.create(),
        scope: "channel",
      });
      const ch = await client.channels.create({
        name: `ch_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
        group: folder.key,
      });
      const path = `${folder.name}.${ch.name}`;
      const { proxy, client: local } = await createProxiedTestClient({
        retry: FAST_RETRY,
        onRetry: quiet,
      });
      await waitForStreamLive(local.connection);
      await local.channels.lookUp([path]);
      await expect.poll(() => local.groups.getCachedPath(folder.key)).toBeDefined();
      await proxy.sever();
      await expect.poll(() => local.connection.status.details.streamLive).toBe(false);
      // A change made while the stream is down never arrives.
      const renamed = id.create();
      await client.groups.rename(folder.key, renamed);
      // The client holds the old folder name until its reconcile reads the folder.
      const hold = holdRequests(local, "/group/retrieve");
      await proxy.restore();
      await waitForStreamLive(local.connection);
      expect(local.groups.store.get(folder.key)?.name).toEqual(folder.name);
      const send = spyOnSend(local);
      const keys = local.channels
        .lookUp([path])
        .then((chs) => chs.map(({ key }) => key));
      await expect(keys).rejects.toThrow(
        new NotFoundError(
          `${path} does not exist. Did you mean ${renamed}.${ch.name}?`,
        ),
      );
      expect(requestsTo(send, "/channel/retrieve")).toContainEqual({
        where: { or: [{ path: { eq: path } }] },
        strict: true,
        includePath: true,
      });
      hold.release();
    }, 30000);

    it("goes to the cluster for a request narrowed beyond names", async () => {
      const { proxy, client: local } = await createProxiedTestClient({
        retry: FAST_RETRY,
        onRetry: quiet,
      });
      const ch = await createVirtual(local);
      await proxy.sever();
      // The store cannot prove it holds every virtual channel named this, so
      // any field narrowing the request beyond names disqualifies it.
      await expect(
        local.channels.retrieve({ name: [ch.name], virtual: true }),
      ).rejects.toThrow();
    }, 30000);

    it("stops resolving a stale name after a rename", async () => {
      const ch = await createVirtual();
      const renamed = `qry_${id.create()}`;
      await client.channels.rename(ch.key, renamed);
      expect(await client.channels.retrieve([ch.name])).toHaveLength(0);
      const res = await client.channels.retrieve([renamed]);
      expect(res).toHaveLength(1);
      expect(res[0].key).toEqual(ch.key);
    });
  });

  describe("onChange", () => {
    it("delivers a remote rename to a subscribed single query", async () => {
      const ch = await createVirtual();
      const handler = vi.fn();
      const off = client.channels.watch(ch.key).onChange(handler);
      try {
        await client.channels.retrieve(ch.key);
        const renamed = `qry_renamed_${id.create()}`;
        await remote.channels.rename(ch.key, renamed);
        await expect
          .poll(() => {
            const cached = client.channels.watch(ch.key).getCached();
            return query.isLive(cached) && cached.name === renamed;
          })
          .toBe(true);
        expect(handler).toHaveBeenCalled();
      } finally {
        off();
      }
    });

    it("delivers a remote delete as a deleted result carrying the corpse", async () => {
      const ch = await createVirtual();
      const results: Array<query.Cached<channel.Channel> | undefined> = [];
      const off = client.channels.watch(ch.key).onChange((c) => results.push(c));
      try {
        await client.channels.retrieve(ch.key);
        await remote.channels.delete(ch.key);
        await expect
          .poll(() => query.Deleted.matches(client.channels.watch(ch.key).getCached()))
          .toBe(true);
        const last = expectDeleted(results.at(-1));
        expect(last.corpse.name).toEqual(ch.name);
        await expect(client.channels.retrieve(ch.key)).rejects.toThrow("deleted");
      } finally {
        off();
      }
    });

    it(
      "should admit a renamed channel to a name query locally",
      { retry: RECONCILE_RETRY },
      async () => {
        const ch = await createVirtual();
        const name = `qry_wanted_${id.create()}`;
        const list = client.channels.watch({ where: { name: { in: [name] } } });
        const off = list.onChange(vi.fn());
        try {
          expect((await list.retrieve()).records).toEqual([]);
          const count = await countRequests(client);
          await client.channels.rename(ch.key, name);
          expect(list.getCached()?.records.map((c) => c.key)).toEqual([ch.key]);
          await sleep.sleep(TimeSpan.milliseconds(250));
          expect(count.to("/channel/dispatch")).toHaveLength(1);
          expect(retrievesOf(count, [ch.key])).toEqual([]);
        } finally {
          off();
        }
      },
    );
  });

  describe("calculated channel cached without a status", () => {
    // Outlasts the query layer's refetch debounce.
    const REFETCH_WINDOW = 150;
    const FAILED = "Failed to compile calculation";

    interface Calculated {
      calc: channel.Channel;
      source: channel.Channel;
    }

    const createCalculated = async (): Promise<Calculated> => {
      const source = await createVirtual();
      const calc = await client.channels.create({
        name: `qry_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${source.name} * 2`,
      });
      return { calc, source };
    };

    /** Reads the status of ch with a client that holds nothing in its cache. */
    const readStatus = async (ch: channel.Channel) => {
      const [read] = await createTestClient().channels.retrieve({
        where: { key: { in: [ch.key] } },
        includeStatus: true,
      });
      return read.status;
    };

    /**
     * Deletes the input of a calculated channel, so the Core writes an error status to
     * its calculation.
     * @returns the status.
     */
    const breakCalculation = async ({
      calc,
      source,
    }: Calculated): Promise<channel.Status> => {
      await client.channels.delete(source.key);
      await expect
        .poll(async () => (await readStatus(calc))?.message, { interval: 200 })
        .toBe(FAILED);
      const status = await readStatus(calc);
      assert(status != null);
      return status;
    };

    const createCalculatedWithStatus = async () => {
      const calculated = await createCalculated();
      await breakCalculation(calculated);
      return calculated.calc;
    };

    const createCalculatedWithoutStatus = async () => (await createCalculated()).calc;

    it("should fetch the status after a status-free fetch", async () => {
      const calc = await createCalculatedWithStatus();
      const local = createTestClient();
      await local.channels.retrieve([calc.key]);
      expect(local.channels.watch(calc.key).getCached()).toBeUndefined();
      const retrieved = await local.channels.retrieve(calc.key);
      expect(retrieved.status?.message).toBe(FAILED);
      expect(
        expectLive(local.channels.watch(calc.key).getCached()).status?.message,
      ).toBe(FAILED);
    });

    it("should fetch the status after a channel arrives on the stream", async () => {
      const calc = await createCalculatedWithStatus();
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      const seen: (channel.Status | undefined)[] = [];
      const stop = local.channels.watch(calc.key).onChange((cached) => {
        if (query.isLive(cached)) seen.push(cached.status);
      });
      try {
        await client.channels.rename(calc.key, `qry_${id.create()}`);
        await expect.poll(() => seen.at(-1)?.message).toBe(FAILED);
        expect(seen.every((st) => st != null)).toBe(true);
      } finally {
        stop();
      }
    });

    it("should fetch the status for a subscriber with no fetch", async () => {
      const calc = await createCalculatedWithStatus();
      const local = createTestClient();
      await local.channels.retrieve([calc.key]);
      const seen: (channel.Status | undefined)[] = [];
      const stop = local.channels.watch(calc.key).onChange((cached) => {
        if (query.isLive(cached)) seen.push(cached.status);
      });
      try {
        await expect.poll(() => seen.at(-1)?.message).toBe(FAILED);
        expect(seen.every((st) => st != null)).toBe(true);
      } finally {
        stop();
      }
    });

    it("should hold the status through the grace window", async () => {
      const calc = await createCalculatedWithStatus();
      const local = createTestClient();
      await local.channels.retrieve([calc.key]);
      const stop = local.channels.watch(calc.key).onChange(() => {});
      stop();
      const retrieved = await local.channels.retrieve(calc.key);
      expect(retrieved.status?.message).toBe(FAILED);
    });

    it(
      "should cost one fetch for a query with no status row",
      { retry: RECONCILE_RETRY },
      async () => {
        const calc = await createCalculatedWithoutStatus();
        const local = createTestClient();
        await local.channels.retrieve([calc.key]);
        const count = await countRequests(local);
        const stop = local.channels.watch(calc.key).onChange(() => {});
        try {
          const retrieved = await local.channels.retrieve(calc.key);
          expect(retrieved.status).toBeUndefined();
          await local.channels.retrieve(calc.key);
          const cached = expectLive(local.channels.watch(calc.key).getCached());
          expect(cached.key).toBe(calc.key);
          expect(cached.status).toBeUndefined();
          await sleep.sleep(TimeSpan.milliseconds(REFETCH_WINDOW));
          expect(count.to("/status/retrieve")).toEqual([]);
          expect(retrievesOf(count, [calc.key])).toHaveLength(1);
        } finally {
          stop();
        }
      },
    );

    it("should cost one fetch for a list", { retry: RECONCILE_RETRY }, async () => {
      const calcs = await Promise.all([
        createCalculatedWithoutStatus(),
        createCalculatedWithoutStatus(),
        createCalculatedWithoutStatus(),
      ]);
      const keys = calcs.map(({ key }) => key);
      const local = createTestClient();
      await local.channels.retrieve(keys);
      const count = await countRequests(local);
      const stops = keys.map((key) => local.channels.watch(key).onChange(() => {}));
      try {
        await Promise.all(keys.map(async (key) => await local.channels.retrieve(key)));
        await sleep.sleep(TimeSpan.milliseconds(REFETCH_WINDOW));
        expect(count.to("/status/retrieve")).toEqual([]);
        expect(retrievesOf(count, keys)).toHaveLength(1);
      } finally {
        stops.forEach((stop) => stop());
      }
    });

    it("should deliver a status written after a fetch found none", async () => {
      const { calc, source } = await createCalculated();
      const local = createTestClient();
      await local.channels.retrieve([calc.key]);
      const seen: (channel.Status | undefined)[] = [];
      const stop = local.channels.watch(calc.key).onChange((cached) => {
        if (query.isLive(cached)) seen.push(cached.status);
      });
      await waitForStreamLive(local.connection);
      try {
        await local.channels.retrieve(calc.key);
        await client.channels.delete(source.key);
        await expect.poll(() => seen.at(-1)?.message).toBe(FAILED);
      } finally {
        stop();
      }
    });

    it(
      "should read the cached channels once for a calculation that it does not hold",
      { retry: RECONCILE_RETRY },
      async () => {
        const held = await createCalculatedWithoutStatus();
        const other = await createCalculated();
        const local = createTestClient();
        await local.channels.retrieve([held.key]);
        await local.connect();
        await waitForStreamLive(local.connection);
        const count = await countRequests(local);
        const { owner } = await breakCalculation(other);
        assert(owner != null);
        await expect.poll(() => retrievesOf(count, [held.key])).toHaveLength(1);
        const messages: string[] = [];
        const stop = local.statuses.onWrite((st) => {
          if (st.owner?.key === owner.key) messages.push(st.message);
        });
        try {
          await remote.statuses.set({
            owner,
            name: other.calc.name,
            variant: "error",
            message: "failed again",
            time: TimeStamp.now(),
          });
          await expect.poll(() => messages).toContain("failed again");
          await sleep.sleep(TimeSpan.milliseconds(REFETCH_WINDOW));
          expect(retrievesOf(count, [held.key])).toHaveLength(1);
        } finally {
          stop();
        }
      },
    );

    it(
      "should read only the channels that entered the cache after the last read",
      { retry: RECONCILE_RETRY },
      async () => {
        const first = await createCalculatedWithoutStatus();
        const other = await createCalculated();
        const local = createTestClient();
        await local.channels.retrieve([first.key]);
        await local.connect();
        await waitForStreamLive(local.connection);
        const count = await countRequests(local);
        const { owner } = await breakCalculation(other);
        assert(owner != null);
        await expect.poll(() => retrievesOf(count, [first.key])).toHaveLength(1);
        const second = await createCalculatedWithoutStatus();
        await local.channels.retrieve([second.key]);
        const before = retrievesOf(count, [second.key]).length;
        await remote.statuses.set({
          owner,
          name: other.calc.name,
          variant: "error",
          message: "failed again",
          time: TimeStamp.now(),
        });
        await expect
          .poll(() => retrievesOf(count, [second.key]))
          .toHaveLength(before + 1);
        const read = channel.retrieveRequestZ.parse(
          retrievesOf(count, [second.key]).at(-1),
        );
        expect(read.includeStatus).toBe(true);
        expect(read.where?.key?.in).not.toContain(first.key);
        expect(retrievesOf(count, [first.key])).toHaveLength(1);
      },
    );

    it(
      "should never fetch for a list of plain channels",
      { retry: RECONCILE_RETRY },
      async () => {
        const keys = (
          await Promise.all([createVirtual(), createVirtual(), createVirtual()])
        ).map(({ key }) => key);
        const local = createTestClient();
        await local.channels.retrieve(keys);
        const count = await countRequests(local);
        const stops = keys.map((key) => local.channels.watch(key).onChange(() => {}));
        try {
          for (const key of keys) {
            expect(expectLive(local.channels.watch(key).getCached()).key).toBe(key);
            await local.channels.retrieve(key);
          }
          await sleep.sleep(TimeSpan.milliseconds(REFETCH_WINDOW));
          expect(count.to("/status/retrieve")).toHaveLength(0);
          expect(retrievesOf(count, keys)).toEqual([]);
        } finally {
          stops.forEach((stop) => stop());
        }
      },
    );
  });

  describe("statuses", () => {
    it("composes statuses only for a request that includes them", async () => {
      const source = await createVirtual();
      const ch = await client.channels.create({
        name: `qry_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${source.name} * 2`,
      });
      // The Core writes an error status to the calculation once its input is gone.
      await client.channels.delete(source.key);
      const local = createTestClient();
      await local.connect();
      const where = { key: { in: [ch.key] } };
      const [bare] = await local.channels.retrieve({ where });
      expect(bare.status).toBeUndefined();
      await expect
        .poll(
          async () =>
            (await local.channels.retrieve({ where, includeStatus: true }))[0].status
              ?.variant,
        )
        .toEqual("error");
    });

    it("delivers a remote status change to a request that includes them", async () => {
      const source = await createVirtual();
      const ch = await client.channels.create({
        name: `qry_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${source.name} * 2`,
      });
      const list = client.channels.watch({
        where: { key: { in: [ch.key] } },
        includeStatus: true,
      });
      const results: Array<channel.Channel[] | undefined> = [];
      const off = list.onChange((w) => results.push(w?.records));
      try {
        await list.retrieve();
        // The Core writes an error status to the calculation once its input is gone.
        await client.channels.delete(source.key);
        await expect.poll(() => results.at(-1)?.[0]?.status?.variant).toEqual("error");
      } finally {
        off();
      }
    });
  });
});

describe("old API edits of a calculated channel", () => {
  it("should reach a client that holds the channel in its cache", async () => {
    const local = createTestClient();
    // The local client must stream before the edit, or it misses the edit's broadcast.
    await local.connect();
    await waitForStreamLive(local.connection);
    const source = await local.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const ch = await local.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
      expression: `return ${source.name} * 2`,
    });
    // A watch makes the cache hold the calculated channel.
    const stop = local.channels.watch(ch.key).onChange(() => {});
    try {
      await local.channels.retrieve(ch.key);
      const operations: channel.Operation[] = [
        { type: "avg", resetChannel: 0, duration: TimeSpan.seconds(5) },
      ];
      await remote.channels.dispatch(
        ch.key,
        channel.set({ path: ["operations"], value: operations }),
      );
      await expect
        .poll(() => expectLive(local.channels.watch(ch.key).getCached()).operations)
        .toEqual(operations);
    } finally {
      stop();
    }
  });
});
