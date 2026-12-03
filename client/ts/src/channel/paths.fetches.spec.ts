// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Middleware } from "@synnaxlabs/freighter";
import { DataType, id, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { group } from "@/group";
import type { Synnax } from "@/index";
import { query } from "@/query";
import type { resource } from "@/resource";
import {
  createTestClient,
  createTestClientWithPolicy,
  waitForCacheCurrent,
} from "@/testutil";

const remote = createTestClient();

const createFolder = async (
  scope: resource.Type = "channel",
  key?: group.Key,
): Promise<group.Group> =>
  await remote.groups.create({ key, name: id.create(), scope });

const createChannel = async (folder?: group.Group): Promise<channel.Channel> =>
  await remote.channels.create({
    name: `path_${id.create()}`,
    dataType: DataType.FLOAT32,
    virtual: true,
    group: folder?.key,
  });

/** Longer than the debounce of a refetch and the trip to the Core. */
const SETTLE = TimeSpan.milliseconds(600);

const settle = async () =>
  await new Promise((resolve) => setTimeout(resolve, SETTLE.milliseconds));

interface Counting {
  client: Synnax;
  retrieves: () => number;
}

/** @returns middleware that counts the channel retrieves of a client. */
const createCounter = (): { counter: Middleware; retrieves: () => number } => {
  let count = 0;
  const counter: Middleware = async (ctx, next) => {
    if (ctx.target.endsWith("/channel/retrieve")) count++;
    return await next(ctx);
  };
  return { counter, retrieves: () => count };
};

/**
 * Connects a client that counts the channel retrieves it sends. The change stream
 * told it of no folder made before.
 */
const connectCounting = async (): Promise<Counting> => {
  const { counter, retrieves } = createCounter();
  const client = createTestClient({ middleware: [counter] });
  onTestFinished(async () => await client.close());
  await client.connect();
  return { client, retrieves };
};

/**
 * Connects a client that counts the channel retrieves it sends, as a user that can
 * retrieve only the resources and the built-in channels, and waits until its cache is
 * current. The Core leaves each other channel and folder out of the change stream of
 * the user, so the writes of other spec files cannot make the client fetch.
 */
const connectCountingAs = async (resources: resource.ID[]): Promise<Counting> => {
  const builtIns = await remote.channels.retrieve({ where: { builtIn: { eq: true } } });
  const { counter, retrieves } = createCounter();
  const client = await createTestClientWithPolicy(
    remote,
    {
      name: "visible",
      objects: [
        ...resources,
        ...builtIns.map(({ key }) => channel.resourceID(key)),
        framer.TYPE_RESOURCE_ID,
      ],
      actions: ["retrieve"],
    },
    undefined,
    { middleware: [counter] },
  );
  onTestFinished(async () => await client.close());
  await waitForCacheCurrent(client);
  return { client, retrieves };
};

/** How long a scenario runs again, to see past the writes of other spec files. */
const RETRY_FOR = TimeSpan.seconds(10);

/**
 * @returns the fewest extra retrieves that the scenario sends in the runs that start
 * within RETRY_FOR. Other spec files write channels and folders on the same Core, which
 * can only add retrieves, so the fewest is the count that the scenario itself causes.
 * It stops early at want.
 */
const fewestRetrieves = async (
  want: number,
  scenario: () => Promise<number>,
): Promise<number> => {
  const deadline = TimeStamp.now().add(RETRY_FOR);
  let fewest = Infinity;
  do fewest = Math.min(fewest, await scenario());
  while (fewest > want && TimeStamp.now().before(deadline));
  return fewest;
};

describe("channel path fetches", () => {
  beforeAll(async () => await remote.connect());

  it("should not fetch a watched answer again when a channel outside it is created in a folder the client has not read", async () => {
    const fewest = await fewestRetrieves(0, async () => {
      const folder = await createFolder();
      const watched = await createChannel();
      const { client, retrieves } = await connectCounting();
      const live = client.channels.watch({
        where: { key: { in: [watched.key] } },
        includePath: true,
      });
      onTestFinished(live.onChange(() => {}));
      await live.retrieve();
      await settle();
      const before = retrieves();
      const outside = await createChannel(folder);
      await expect.poll(() => client.channels.store.has(outside.key)).toBe(true);
      await settle();
      return retrieves() - before;
    });
    expect(fewest).toEqual(0);
  });

  it("should not fetch a watched answer again each time a channel outside it is renamed", async () => {
    const fewest = await fewestRetrieves(0, async () => {
      const folder = await createFolder();
      const watched = await createChannel();
      const outside = await createChannel(folder);
      const { client, retrieves } = await connectCounting();
      await client.channels.retrieve(outside.key);
      const live = client.channels.watch({
        where: { key: { in: [watched.key] } },
        includePath: true,
      });
      onTestFinished(live.onChange(() => {}));
      await live.retrieve();
      await settle();
      const before = retrieves();
      for (let i = 0; i < 3; i++) {
        const name = `path_${id.create()}`;
        await remote.channels.rename(outside.key, name);
        await expect
          .poll(() => client.channels.store.get(outside.key)?.name)
          .toEqual(name);
        await settle();
      }
      return retrieves() - before;
    });
    expect(fewest).toEqual(0);
  });

  it("should send one channel retrieve when a watch subscribes after its first retrieve", async () => {
    const fewest = await fewestRetrieves(1, async () => {
      const folder = await createFolder();
      const ch = await createChannel(folder);
      const { client, retrieves } = await connectCounting();
      await client.channels.retrieve(ch.key);
      const before = retrieves();
      const live = client.channels.watch({
        where: { key: { in: [ch.key] } },
        includePath: true,
      });
      await live.retrieve();
      onTestFinished(live.onChange(() => {}));
      await settle();
      return retrieves() - before;
    });
    expect(fewest).toEqual(1);
  });

  it("should not fetch an answer that filters by path again when a folder of another scope is deleted", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const other = await createFolder("schematic");
    // Each channel change refetches a path answer, so the client sees only its own.
    const { client, retrieves } = await connectCountingAs([
      group.resourceID(folder.key),
      group.resourceID(other.key),
      channel.resourceID(ch.key),
    ]);
    await client.groups.retrieve({ key: other.key });
    const live = client.channels.watch({
      where: { path: { eq: `${folder.name}.${ch.name}` } },
    });
    onTestFinished(live.onChange(() => {}));
    await live.retrieve();
    await settle();
    const before = retrieves();
    await remote.groups.delete(other.key);
    await expect.poll(() => client.groups.store.has(other.key)).toBe(false);
    await settle();
    expect(retrieves() - before).toEqual(0);
  });

  it("should fetch an answer that filters by path again when a channel folder new to the client appears", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const createdKey = uuid.create();
    const { client, retrieves } = await connectCountingAs([
      group.resourceID(folder.key),
      group.resourceID(createdKey),
      channel.resourceID(ch.key),
    ]);
    const live = client.channels.watch({
      where: { path: { eq: `${folder.name}.${ch.name}` } },
    });
    onTestFinished(live.onChange(() => {}));
    await live.retrieve();
    await settle();
    const before = retrieves();
    const created = await createFolder("channel", createdKey);
    await expect.poll(() => client.groups.store.has(created.key)).toBe(true);
    await settle();
    // A new folder and a rename of a folder that the client never read reach the group
    // table alike, and the rename can change what the path matches.
    expect(retrieves() - before).toEqual(1);
  });
  it("should answer a single query for a path from the cache once a fetch has read the path", async () => {
    const fewest = await fewestRetrieves(0, async () => {
      const folder = await createFolder();
      const ch = await createChannel(folder);
      const { client, retrieves } = await connectCounting();
      await client.channels.retrieve({
        where: { key: { in: [ch.key] } },
        includePath: true,
      });
      const before = retrieves();
      const got = await client.channels.retrieve({ key: ch.key, includePath: true });
      expect(got.path).toEqual(`${folder.name}.${ch.name}`);
      return retrieves() - before;
    });
    expect(fewest).toEqual(0);
  });

  it("should read the paths of the single queries of one tick in one fetch", async () => {
    const fewest = await fewestRetrieves(1, async () => {
      const folders = await Promise.all([
        createFolder(),
        createFolder(),
        createFolder(),
      ]);
      const chs = await Promise.all(folders.map(createChannel));
      const { client, retrieves } = await connectCounting();
      await client.channels.retrieve(chs.map(({ key }) => key));
      const before = retrieves();
      const got = await Promise.all(
        chs.map(({ key }) => client.channels.retrieve({ key, includePath: true })),
      );
      expect(got.map(({ path }) => path)).toEqual(
        chs.map((ch, i) => `${folders[i].name}.${ch.name}`),
      );
      return retrieves() - before;
    });
    expect(fewest).toEqual(1);
  });

  it("should compose the path of a watched single query again after a folder rename", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const { client } = await connectCounting();
    const live = client.channels.watch({ key: ch.key, includePath: true });
    let latest: channel.Channel | undefined;
    onTestFinished(
      live.onChange((c) => {
        if (query.isLive(c)) latest = c;
      }),
    );
    latest = await live.retrieve();
    expect(latest.path).toEqual(`${folder.name}.${ch.name}`);
    const renamed = id.create();
    await remote.groups.rename(folder.key, renamed);
    await expect.poll(() => latest?.path).toEqual(`${renamed}.${ch.name}`);
  });
});
