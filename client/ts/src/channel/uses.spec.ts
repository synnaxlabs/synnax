// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import { channel } from "@/channel";
import { labjack } from "@/labjack";
import { query } from "@/query";
import {
  countRequests,
  createTestClient,
  expectUsesFetchOnlyOnMatch,
  RECONCILE_RETRY,
  requestsTo,
  spyOnSend,
  waitForEarlierChanges,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

const createChannel = async (): Promise<channel.Channel> =>
  await client.channels.create({
    name: `used_${id.create()}`,
    dataType: "float32",
    virtual: true,
  });

const createSchematic = async (ch: channel.Channel) => {
  const proj = await client.projects.create({ name: `uses-${id.create()}` });
  return await client.schematics.create({
    project: proj.key,
    name: `uses-${id.create()}`,
    nodes: [
      {
        key: "value",
        position: { x: 0, y: 0 },
        config: { variant: "readout", channel: ch.key },
      },
    ],
  });
};

describe("Uses", () => {
  it("should keep only used or only unused channels", async () => {
    const used = await createChannel();
    const unused = await createChannel();
    await createSchematic(used);
    const keys = [used.key, unused.key];
    const retrieveKeys = async (isUsed: boolean) =>
      (
        await client.channels.retrieve({
          where: { key: { in: keys }, used: { eq: isUsed } },
        })
      ).map((ch) => ch.key);
    expect(await retrieveKeys(true)).toEqual([used.key]);
    expect(await retrieveKeys(false)).toEqual([unused.key]);
  });

  it("should refresh an initially empty used query after a link and unlink", async () => {
    await client.connect();
    await waitForStreamLive(client.connection);
    const ch = await createChannel();
    const key = { eq: ch.key };
    const watch = client.channels.watch({
      where: { key, used: { eq: true } },
      includeUses: true,
    });
    onTestFinished(watch.onChange(() => {}));
    expect((await watch.retrieve()).records).toEqual([]);
    const sch = await createSchematic(ch);
    await expect
      .poll(() => watch.getCached()?.records[0]?.uses)
      .toEqual([
        { id: { type: "schematic", key: sch.key }, direction: "read", points: [] },
      ]);
    await client.schematics.delete(sch.key);
    await expect.poll(() => watch.getCached()?.records).toEqual([]);
    const unused = await client.channels.retrieve({
      where: { key, used: { eq: false } },
    });
    expect(unused.map(({ key }) => key)).toEqual([ch.key]);
  });

  it.each([false, true])(
    "should fetch direct reads while a used watch holds a match of %s",
    async (linked) => {
      const ch = await createChannel();
      if (linked) await createSchematic(ch);
      const reader = createTestClient();
      await reader.connect();
      await waitForStreamLive(reader.connection);
      const q = {
        where: { key: { eq: ch.key }, used: { eq: true } },
        includeUses: true,
      };
      // Only the requests of the watch carry a limit.
      const list = reader.channels.watch({ ...q, limit: 10 });
      const stop = list.onChange(() => {});
      onTestFinished(stop);
      expect((await list.retrieve()).records).toHaveLength(linked ? 1 : 0);
      const send = spyOnSend(reader);
      const count = (watched: boolean) =>
        requestsTo(send, "/channel/retrieve")
          .map((r) => channel.retrieveRequestZ.parse(r))
          .filter(
            ({ where, limit }) =>
              where?.key?.eq === ch.key && (limit != null) === watched,
          ).length;
      // The watch fetches again when any session changes a channel, so poll for a read
      // that the cache answers.
      await expect
        .poll(async () => {
          const before = count(true);
          await list.retrieve();
          return count(true) - before;
        })
        .toBe(0);
      for (const n of [1, 2, 3]) {
        if (n === 3) stop();
        expect(await reader.channels.retrieve(q)).toHaveLength(linked ? 1 : 0);
        expect(count(false)).toBe(n);
      }
    },
  );

  it("should list a schematic that reads the channel", async () => {
    const ch = await createChannel();
    const sch = await createSchematic(ch);
    const retrieved = mustAt(
      await client.channels.retrieve({
        where: { key: { eq: ch.key } },
        includeUses: true,
      }),
      0,
    );
    expect(retrieved.uses).toEqual([
      { id: { type: "schematic", key: sch.key }, direction: "read", points: [] },
    ]);
  });

  it("should return empty uses for a channel that nothing uses", async () => {
    const ch = await createChannel();
    const retrieved = mustAt(
      await client.channels.retrieve({
        where: { key: { eq: ch.key } },
        includeUses: true,
      }),
      0,
    );
    expect(retrieved.uses).toEqual([]);
  });

  it("should list the uses and the path of a channel in one request", async () => {
    const folder = await client.groups.create({ name: id.create(), scope: "channel" });
    const ch = await client.channels.create({
      name: `used_${id.create()}`,
      dataType: "float32",
      virtual: true,
      group: folder.key,
    });
    const sch = await createSchematic(ch);
    // A client that caches no folder reads the path only from the retrieve.
    const later = createTestClient();
    onTestFinished(async () => await later.close());
    const retrieved = mustAt(
      await later.channels.retrieve({
        where: { key: { eq: ch.key } },
        includeUses: true,
        includePath: true,
      }),
      0,
    );
    expect(retrieved.uses).toEqual([
      { id: { type: "schematic", key: sch.key }, direction: "read", points: [] },
    ]);
    expect(retrieved.path).toEqual(`${folder.handle}.${ch.handle}`);
  });

  it("should leave uses out when the request does not ask for them", async () => {
    const ch = await createChannel();
    await createSchematic(ch);
    const retrieved = await client.channels.retrieve(ch.key);
    expect(retrieved.uses).toBeUndefined();
  });

  it("should read the uses again after a schematic starts to use the channel", async () => {
    const ch = await createChannel();
    const request = { where: { key: { eq: ch.key } }, includeUses: true };
    await client.channels.retrieve(request);
    const sch = await createSchematic(ch);
    await expect
      .poll(async () => mustAt(await client.channels.retrieve(request), 0).uses)
      .toEqual([
        { id: { type: "schematic", key: sch.key }, direction: "read", points: [] },
      ]);
  });

  describe("a channel retrieved by its key", () => {
    it("should hold its uses when asked for them", async () => {
      const ch = await createChannel();
      const sch = await createSchematic(ch);
      const reader = createTestClient();
      // The bare read leaves a cached channel with no uses.
      expect((await reader.channels.retrieve(ch.key)).uses).toBeUndefined();
      const found = await reader.channels.retrieve({ key: ch.key, includeUses: true });
      expect(found.uses).toEqual([
        { id: { type: "schematic", key: sch.key }, direction: "read", points: [] },
      ]);
    });

    it("should show the uses of a cached channel to a subscriber, and follow them", async () => {
      const ch = await createChannel();
      const reader = createTestClient();
      await reader.connect();
      await reader.channels.retrieve(ch.key);
      const live = reader.channels.watch({ key: ch.key, includeUses: true });
      let uses: channel.Use[] | undefined;
      onTestFinished(
        live.onChange((c) => (uses = query.isLive(c) ? c.uses : undefined)),
      );
      await expect.poll(() => uses).toEqual([]);
      const sch = await createSchematic(ch);
      await expect
        .poll(() => uses)
        .toEqual([
          { id: { type: "schematic", key: sch.key }, direction: "read", points: [] },
        ]);
    });

    it("should read the uses of many channels in one request", async () => {
      const channels = await Promise.all([createChannel(), createChannel()]);
      const reader = createTestClient();
      await reader.channels.retrieve({
        where: { key: { in: channels.map(({ key }) => key) } },
      });
      const count = await countRequests(reader);
      await Promise.all(
        channels.map(({ key }) => reader.channels.retrieve({ key, includeUses: true })),
      );
      expect(count.to("/channel/retrieve")).toHaveLength(1);
    });
  });

  describe("the points of a task", () => {
    const createTask = async (channels: channel.Channel[]) => {
      const rack = await client.racks.create({ name: `uses-${id.create()}` });
      const createDevice = async () =>
        await client.labjack.devices.create({
          rack: rack.key,
          name: `uses-${id.create()}`,
          serial: Math.floor(Math.random() * 0xfffffffe) + 1,
          connection: "LJM_ctUSB",
          model: "t7",
        });
      const dev = await createDevice();
      const other = await createDevice();
      const configOf = (port: string, device = dev.key) => ({
        device,
        channels: channels.map((ch, i) => ({
          type: "analog",
          key: `${i}`,
          channel: ch.key,
          port: i === 0 ? port : `AIN${100 + i}`,
        })),
      });
      const tsk = await rack.createTask({
        name: `uses-${id.create()}`,
        type: "labjack_read",
        config: configOf("AIN0"),
      });
      const use = (address: string) => ({
        id: { type: "task", key: tsk.key },
        direction: "write",
        points: [
          {
            device: { type: "labjack_device", key: dev.key },
            address,
            names: [],
            disabled: false,
          },
        ],
      });
      const move = async (port: string, device?: string): Promise<void> => {
        await client.tasks.configure({
          key: tsk.key,
          name: tsk.name,
          type: "labjack_read",
          config: configOf(port, device),
        });
      };
      return { tsk, dev, other, use, move };
    };

    const usesRequest = (ch: channel.Channel) => ({
      where: { key: { eq: ch.key } },
      includeUses: true,
    });

    it("should name the device and the port that a task reads", async () => {
      const ch = await createChannel();
      const { use } = await createTask([ch]);
      const retrieved = mustAt(await client.channels.retrieve(usesRequest(ch)), 0);
      expect(retrieved.uses).toEqual([use("AIN0")]);
    });

    it("should read the uses again after a task starts to use the channel", async () => {
      await client.connect();
      await waitForStreamLive(client.connection);
      const ch = await createChannel();
      const sch = await createSchematic(ch);
      const live = client.channels.watch(usesRequest(ch));
      onTestFinished(live.onChange(() => {}));
      await live.retrieve();
      const cachedUses = () => live.getCached()?.records[0]?.uses;
      const schematicUse = {
        id: { type: "schematic", key: sch.key },
        direction: "read",
        points: [],
      };
      expect(cachedUses()).toEqual([schematicUse]);
      const { use } = await createTask([ch]);
      await expect.poll(cachedUses).toEqual([use("AIN0"), schematicUse]);
    });

    it("should follow a port change that keeps the channel", async () => {
      await client.connect();
      await waitForStreamLive(client.connection);
      const ch = await createChannel();
      const { use, move } = await createTask([ch]);
      const live = client.channels.watch(usesRequest(ch));
      onTestFinished(live.onChange(() => {}));
      await live.retrieve();
      const cachedUses = () => live.getCached()?.records[0]?.uses;
      expect(cachedUses()).toEqual([use("AIN0")]);
      await move("AIN5");
      await expect.poll(cachedUses).toEqual([use("AIN5")]);
    });

    it("should follow a port change in a search by point", async () => {
      await client.connect();
      await waitForStreamLive(client.connection);
      const ch = await createChannel();
      const { dev, move } = await createTask([ch]);
      const deviceWord = mustAt(dev.name.split("-"), 1);
      const watch = async (port: string) => {
        const live = client.channels.watch({
          searchTerm: `${deviceWord} ${port}`,
          byPoint: true,
        });
        onTestFinished(live.onChange(() => {}));
        await live.retrieve();
        return () => live.getCached()?.records.some(({ key }) => key === ch.key);
      };
      const [before, after] = [await watch("AIN0"), await watch("AIN5")];
      expect(before()).toBe(true);
      expect(after()).toBe(false);
      await move("AIN5");
      await expect.poll(after).toBe(true);
      await expect.poll(before).toBe(false);
      // The first move can follow the event of the new channel instead.
      await move("AIN0");
      await expect.poll(before).toBe(true);
      await expect.poll(after).toBe(false);
    });

    describe("on a device", () => {
      const onDevice = (key: string) => ({
        where: { devices: [labjack.device.resourceID(key)] },
        includeUses: true,
      });
      // The reader is another session, which hears of each change from the Core.
      const watchDevices = async (...keys: string[]) => {
        const reader = createTestClient();
        onTestFinished(async () => await reader.close());
        await reader.connect();
        await waitForStreamLive(reader.connection);
        return await Promise.all(
          keys.map(async (key) => {
            const live = reader.channels.watch(onDevice(key));
            onTestFinished(live.onChange(() => {}));
            await live.retrieve();
            return () =>
              live.getCached()?.records.map(({ key, uses }) => ({ key, uses }));
          }),
        );
      };

      it("should list the channels that tasks use on the device", async () => {
        const [first, second] = [await createChannel(), await createChannel()];
        await createChannel();
        const { dev, other } = await createTask([first, second]);
        const keysOn = async (key: string) =>
          (await client.channels.retrieve(onDevice(key))).map(({ key }) => key).sort();
        expect(await keysOn(dev.key)).toEqual([first.key, second.key].sort());
        expect(await keysOn(other.key)).toEqual([]);
      });

      it("should follow a port change that keeps the channel", async () => {
        const ch = await createChannel();
        const { dev, use, move } = await createTask([ch]);
        const cached = mustAt(await watchDevices(dev.key), 0);
        expect(cached()).toEqual([{ key: ch.key, uses: [use("AIN0")] }]);
        await move("AIN5");
        await expect.poll(cached).toEqual([{ key: ch.key, uses: [use("AIN5")] }]);
      });

      it("should follow a channel that moves to another device", async () => {
        const ch = await createChannel();
        const { dev, other, move } = await createTask([ch]);
        const devices = await watchDevices(dev.key, other.key);
        const from = mustAt(devices, 0);
        const to = mustAt(devices, 1);
        expect(from()?.map(({ key }) => key)).toEqual([ch.key]);
        expect(to()).toEqual([]);
        await move("AIN0", other.key);
        await expect.poll(() => to()?.map(({ key }) => key)).toEqual([ch.key]);
        await expect.poll(from).toEqual([]);
      });
    });

    it(
      "should fetch no uses after a rename of the task",
      { retry: RECONCILE_RETRY },
      async () => {
        const ch = await createChannel();
        const { tsk, use, move } = await createTask([ch]);
        const reader = createTestClient();
        onTestFinished(async () => await reader.close());
        await reader.connect();
        await waitForStreamLive(reader.connection);
        // Late news of the create would refetch the uses.
        await waitForEarlierChanges(reader);
        const live = reader.channels.watch(usesRequest(ch));
        onTestFinished(live.onChange(() => {}));
        await live.retrieve();
        // A new link to any channel during that fetch starts a refetch. The count
        // starts after it.
        const count = await countRequests(reader);
        const reads = () =>
          count
            .to("/channel/retrieve")
            .map((r) => channel.retrieveRequestZ.parse(r))
            .filter(({ includeUses }) => includeUses).length;
        const task = reader.tasks.watch(tsk.key);
        onTestFinished(task.onChange(() => {}));
        await task.retrieve();
        const name = `renamed-${id.create()}`;
        await client.tasks.rename(tsk.key, name);
        await expect
          .poll(() => {
            const cached = task.getCached();
            return query.isLive(cached) ? cached.name : undefined;
          })
          .toBe(name);
        expect(reads()).toBe(0);
        // The port change proves that the reader would have fetched by now.
        await move("AIN5");
        await expect
          .poll(() => live.getCached()?.records[0]?.uses)
          .toEqual([use("AIN5")]);
        expect(reads()).toBe(1);
      },
    );
  });

  it(
    "should fetch a list that reads uses again only for a foreign channel it matches",
    { retry: RECONCILE_RETRY },
    async () => {
      const prefix = `uses_${id.create().toLowerCase()}`;
      const otherName = `other_${id.create().toLowerCase()}`;
      const create = async (name: string) =>
        (await client.channels.create({ name, dataType: "float32", virtual: true }))
          .key;
      await expectUsesFetchOnlyOnMatch({
        route: "/channel/retrieve",
        watchMatched: (c) =>
          c.channels.watch({
            where: { handle: { startsWith: prefix } },
            includeUses: true,
          }),
        watchForeign: (c) => c.channels.watch({ where: { handle: { eq: otherName } } }),
        createMatched: async () => await create(`${prefix}_0`),
        createForeign: async () => await create(otherName),
      });
    },
  );
});

describe("Built-in channels", () => {
  it("should match the built-in channels with the built-in line", async () => {
    const cmd = await client.channels.retrieve("sy_task_cmd");
    const user = await createChannel();
    const keys = [cmd.key, user.key];
    const builtin = await client.channels.retrieve({
      where: { key: { in: keys }, builtin: { eq: true } },
    });
    expect(builtin.map((ch) => ch.key)).toEqual([cmd.key]);
    const other = await client.channels.retrieve({
      where: { key: { in: keys }, builtin: { eq: false } },
    });
    expect(other.map((ch) => ch.key)).toEqual([user.key]);
  });
});
