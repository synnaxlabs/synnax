// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, sleep, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { group } from "@/group";
import {
  createChannelGroup,
  createTestClient,
  createTestClientWithPolicy,
  newCalculatedChannel,
  newVirtualChannel,
  spyOnSend,
  waitForStreamLive,
} from "@/testutil";
import { vectors } from "@/testutil/vectors";

describe("Where", () => {
  // The Core assigns channel keys and requires unique handles, so the store creates the
  // channels under temporary handles before the lists open and gives each its vector
  // handle with a suffix after. A client cannot create a built-in channel, and the Core
  // leases a calculated channel to no node, so those vector channels have no part.
  vectors.itFiltersLive(
    vectors.read("channels", channel.payloadZ, channel.whereZ),
    () => {
      const client = createTestClient();
      const run = id.create();
      const keys = new Map<number, number>();
      const handleOf = (handle: string): string => `${handle}_${run}`;
      const creatable = (ch: channel.Payload): boolean =>
        ch.leaseholder === 1 && !ch.builtin && !ch.calculated;
      return {
        client,
        target: "/channel/retrieve",
        prepare: async (records) => {
          const kept = records.filter(([, ch]) => creatable(ch));
          const created = await client.channels.create(
            kept.map(([, ch]) => ({
              handle: `where_${id.create()}`,
              dataType: ch.dataType,
              virtual: ch.virtual,
            })),
          );
          for (const [i, [, ch]] of kept.entries()) keys.set(ch.key, created[i].key);
          return {
            keys: new Map(
              kept.map(([alias, ch]): [string, number] => [
                alias,
                keys.get(ch.key) ?? 0,
              ]),
            ),
            values: new Map<unknown, unknown>([
              ...keys,
              ...records.map(([, ch]): [string, string] => [
                ch.handle,
                handleOf(ch.handle),
              ]),
            ]),
          };
        },
        write: async (records) => {
          const kept = records.filter(([, ch]) => keys.has(ch.key));
          await Promise.all(
            kept.map(([, ch]) =>
              client.channels.dispatch(
                keys.get(ch.key) ?? 0,
                channel.set({ path: ["handle"], value: handleOf(ch.handle) }),
              ),
            ),
          );
        },
        watch: (where) => client.channels.watch({ where }),
      };
    },
  );

  it("should put a calculated channel in a live list of virtual channels", async () => {
    const client = createTestClient();
    await client.connect();
    await waitForStreamLive(client.connection);
    const source = await client.channels.create({
      name: `where_source_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const name = { startsWith: `where_virtual_${source.key}` };
    const all = client.channels.watch({ where: { handle: name } });
    const virtual = client.channels.watch({ where: { virtual: true, handle: name } });
    const closers = [all.onChange(() => {}), virtual.onChange(() => {})];
    try {
      await Promise.all([all.retrieve(), virtual.retrieve()]);
      const calculated = await newCalculatedChannel(
        client,
        `return ${source.handle} * 2`,
        `${name.startsWith}_calculated`,
      );
      const plain = await client.channels.create({
        name: `${name.startsWith}_plain`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const keys = (list: typeof all) =>
        list
          .getCached()
          ?.records.map(({ key }) => key)
          .sort();
      await expect
        .poll(() => keys(all))
        .toEqual(expect.arrayContaining([plain.key, calculated.key]));
      await expect
        .poll(() => keys(virtual))
        .toEqual(expect.arrayContaining([plain.key, calculated.key]));
    } finally {
      for (const close of closers) close();
    }
  });

  it("should order a live list by name, or by handle for a channel with no name", async () => {
    const client = createTestClient();
    await client.connect();
    await waitForStreamLive(client.connection);
    const prefix = `where_order_${id.create().toLowerCase()}`;
    const create = async (handle: string, name: string) =>
      await client.channels.create({
        handle: `${prefix}_${handle}`,
        name: name.length === 0 ? "" : `${prefix}_${name}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
    const c = await create("a", "c");
    const b = await create("b", "");
    const a = await create("z", "a");
    const params = {
      where: { handle: { startsWith: prefix } },
      order: { field: "name", descending: false },
    } as const;
    const list = client.channels.watch(params);
    const close = list.onChange(() => {});
    try {
      await list.retrieve();
      const keys = () => list.getCached()?.records.map(({ key }) => key);
      expect(keys()).toEqual([a.key, b.key, c.key]);
      await client.channels.dispatch(b.key, channel.rename({ name: `${prefix}_d` }));
      await expect.poll(keys).toEqual([a.key, c.key, b.key]);
      const fromCore = await createTestClient().channels.retrieve(params);
      expect(fromCore.map(({ key }) => key)).toEqual([a.key, c.key, b.key]);
    } finally {
      close();
    }
  });

  it("should keep a channel outside the groups out of a live list of the channels within them", async () => {
    const client = createTestClient();
    await client.connect();
    await waitForStreamLive(client.connection);
    const outer = await createChannelGroup(client);
    const inner = await createChannelGroup(client, outer);
    const held = await newVirtualChannel(client, inner);
    const list = client.channels.watch({ where: { within: [outer.key] } });
    const close = list.onChange(() => {});
    try {
      await list.retrieve();
      const outside = await newVirtualChannel(client);
      const nested = await newVirtualChannel(client, inner);
      const keys = () => list.getCached()?.records.map(({ key }) => key);
      await expect.poll(keys).toEqual(expect.arrayContaining([held.key, nested.key]));
      expect(keys()).not.toContain(outside.key);
    } finally {
      close();
    }
  });

  it("should add the channels of a group moved under the groups to a live list of the channels within them", async () => {
    const client = createTestClient();
    await client.connect();
    await waitForStreamLive(client.connection);
    const outer = await createChannelGroup(client);
    const side = await createChannelGroup(client);
    const moved = await newVirtualChannel(client, side);
    const list = client.channels.watch({ where: { within: [outer.key] } });
    const close = list.onChange(() => {});
    try {
      await list.retrieve();
      const keys = () => list.getCached()?.records.map(({ key }) => key) ?? [];
      expect(keys()).not.toContain(moved.key);
      await client.groups.setParent(side.key, group.resourceID(outer.key));
      await expect.poll(keys).toContain(moved.key);
    } finally {
      close();
    }
  });
});

describe("Where with a Core", () => {
  const admin = createTestClient();

  it("should put a hidden calculation's output in a live virtual list with no refetch", async () => {
    const input = await admin.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    // A reader that may retrieve and stream every channel but no calculation.
    const reader = await createTestClientWithPolicy(admin, {
      name: id.create(),
      objects: [channel.resourceID(0), framer.resourceID("")],
      actions: ["retrieve"],
    });
    await waitForStreamLive(reader.connection);
    const where = channel.whereZ.parse({
      virtual: true,
      handle: { startsWith: `where_hidden_${input.key}` },
    });
    const list = reader.channels.watch({ where });
    const close = list.onChange(() => {});
    try {
      await list.retrieve();
      const send = spyOnSend(reader);
      // The output comes first, so the plain channel reaches the list after it.
      const output = await newCalculatedChannel(
        admin,
        `return ${input.handle} * 2`,
        `where_hidden_${input.key}_output`,
      );
      const plain = await admin.channels.create({
        name: `where_hidden_${input.key}_plain`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const keys = () => list.getCached()?.records.map(({ key }) => key);
      await expect.poll(keys).toContain(plain.key);
      expect(keys()).toContain(output.key);
      // Past the debounce of a refetch that the create could start.
      await sleep.sleep(TimeSpan.milliseconds(500));
      expect(keys()).toContain(output.key);
      const listFetches = send.mock.calls.filter(
        ([target, req]) =>
          target === "/channel/retrieve" &&
          (req as { where?: { virtual?: unknown } }).where?.virtual != null,
      );
      expect(listFetches).toHaveLength(0);
      const fromCore = (await reader.channels.retrieve({ where })).map(
        ({ key }) => key,
      );
      expect(fromCore).toEqual(expect.arrayContaining([plain.key, output.key]));
      const cached = list.getCached()?.records.find(({ key }) => key === output.key);
      expect(cached?.calculated).toBe(true);
    } finally {
      close();
    }
  });
});
