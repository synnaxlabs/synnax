// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";

import { channel } from "@/channel";
import { createPathFixtures } from "@/channel/testutil";
import { framer } from "@/framer";
import { group } from "@/group";
import type { Synnax } from "@/index";
import { query } from "@/query";
import type { resource } from "@/resource";
import {
  countRequests,
  createTestClient,
  createTestClientWithPolicy,
  RECONCILE_RETRY,
  retrievesOf,
  waitForCacheCurrent,
} from "@/testutil";

const remote = createTestClient();
const { createChannel } = createPathFixtures(remote);

const createFolder = async (
  scope: resource.Type = "channel",
  key?: group.Key,
): Promise<group.Group> =>
  await remote.groups.create({ key, name: id.create(), scope });

/** Longer than the debounce of a refetch and the trip to the Core. */
const SETTLE = TimeSpan.milliseconds(600);

/**
 * Connects a client that the change stream told of no folder made before, and waits
 * until its cache is current.
 */
const connect = async (): Promise<Synnax> => {
  const client = createTestClient();
  onTestFinished(async () => await client.close());
  await client.connect();
  await waitForCacheCurrent(client);
  return client;
};

/**
 * Connects a client as a user that can retrieve only the resources and the built-in
 * channels, and waits until its cache is current. The Core leaves each other channel
 * and folder out of the change stream of the user, so the writes of other spec files
 * cannot make the client fetch.
 */
const connectAs = async (resources: resource.ID[]): Promise<Synnax> => {
  const builtins = await remote.channels.retrieve({ where: { builtin: { eq: true } } });
  const client = await createTestClientWithPolicy(remote, {
    name: "visible",
    objects: [
      ...resources,
      ...builtins.map(({ key }) => channel.resourceID(key)),
      framer.TYPE_RESOURCE_ID,
    ],
    actions: ["retrieve"],
  });
  onTestFinished(async () => await client.close());
  await waitForCacheCurrent(client);
  return client;
};

describe("channel path fetches", { retry: RECONCILE_RETRY }, () => {
  beforeAll(async () => await remote.connect());

  it("should not fetch a watched answer again when a channel outside it is created in a folder the client has not read", async () => {
    const folder = await createFolder();
    const watched = await createChannel();
    const client = await connect();
    const live = client.channels.watch({
      where: { key: { in: [watched.key] } },
      includePath: true,
    });
    onTestFinished(live.onChange(() => {}));
    await live.retrieve();
    await sleep.sleep(SETTLE);
    const count = await countRequests(client);
    const outside = await createChannel(folder);
    await expect.poll(() => client.channels.store.has(outside.key)).toBe(true);
    await sleep.sleep(SETTLE);
    expect(retrievesOf(count, [watched.key, outside.key])).toEqual([]);
  });

  it("should not fetch a watched answer again each time a channel outside it is renamed", async () => {
    const folder = await createFolder();
    const watched = await createChannel();
    const outside = await createChannel(folder);
    const client = await connect();
    await client.channels.retrieve(outside.key);
    const live = client.channels.watch({
      where: { key: { in: [watched.key] } },
      includePath: true,
    });
    onTestFinished(live.onChange(() => {}));
    await live.retrieve();
    await sleep.sleep(SETTLE);
    const count = await countRequests(client);
    for (let i = 0; i < 3; i++) {
      const name = `path_${id.create()}`;
      await remote.channels.rename(outside.key, name);
      await expect
        .poll(() => client.channels.store.get(outside.key)?.name)
        .toEqual(name);
      await sleep.sleep(SETTLE);
    }
    expect(retrievesOf(count, [watched.key, outside.key])).toEqual([]);
  });

  it("should send one channel retrieve when a watch subscribes after its first retrieve", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    // A write the client sees between the retrieve and the subscribe makes the watch
    // fetch again to reconfirm its answer.
    const client = await connectAs([
      group.resourceID(folder.key),
      channel.resourceID(ch.key),
    ]);
    await client.channels.retrieve(ch.key);
    const count = await countRequests(client);
    const live = client.channels.watch({
      where: { key: { in: [ch.key] } },
      includePath: true,
    });
    await live.retrieve();
    onTestFinished(live.onChange(() => {}));
    await sleep.sleep(SETTLE);
    expect(retrievesOf(count, [ch.key])).toHaveLength(1);
  });

  it("should not fetch an answer that filters by path again when a folder of another scope is deleted", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const other = await createFolder("schematic");
    // A path answer refetches on any channel change, so the client sees only these.
    const client = await connectAs([
      group.resourceID(folder.key),
      group.resourceID(other.key),
      channel.resourceID(ch.key),
    ]);
    await client.groups.retrieve({ key: other.key });
    const live = client.channels.watch({
      where: { path: { eq: `${folder.handle}.${ch.handle}` } },
    });
    onTestFinished(live.onChange(() => {}));
    await live.retrieve();
    await sleep.sleep(SETTLE);
    const count = await countRequests(client);
    await remote.groups.delete(other.key);
    await expect.poll(() => client.groups.store.has(other.key)).toBe(false);
    await sleep.sleep(SETTLE);
    expect(count.to("/channel/retrieve")).toEqual([]);
  });

  it("should fetch an answer that filters by path again when a channel folder new to the client appears", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const createdKey = uuid.create();
    const client = await connectAs([
      group.resourceID(folder.key),
      group.resourceID(createdKey),
      channel.resourceID(ch.key),
    ]);
    const live = client.channels.watch({
      where: { path: { eq: `${folder.handle}.${ch.handle}` } },
    });
    onTestFinished(live.onChange(() => {}));
    await live.retrieve();
    await sleep.sleep(SETTLE);
    const count = await countRequests(client);
    const created = await createFolder("channel", createdKey);
    await expect.poll(() => client.groups.store.has(created.key)).toBe(true);
    await sleep.sleep(SETTLE);
    // A new folder and a rename of a folder that the client never read reach the group
    // table alike, and the rename can change what the path matches.
    expect(count.to("/channel/retrieve")).toHaveLength(1);
  });
  it("should answer a single query for a path from the cache once a fetch has read the path", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const client = await connect();
    await client.channels.retrieve({
      where: { key: { in: [ch.key] } },
      includePath: true,
    });
    const count = await countRequests(client);
    const got = await client.channels.retrieve({ key: ch.key, includePath: true });
    expect(got.path).toEqual(`${folder.handle}.${ch.handle}`);
    expect(retrievesOf(count, [ch.key])).toEqual([]);
  });

  it("should read the paths of the single queries of one tick in one fetch", async () => {
    const folders = await Promise.all([createFolder(), createFolder(), createFolder()]);
    const chs = await Promise.all(folders.map(createChannel));
    const keys = chs.map(({ key }) => key);
    const client = await connect();
    await client.channels.retrieve(keys);
    const count = await countRequests(client);
    const got = await Promise.all(
      keys.map((key) => client.channels.retrieve({ key, includePath: true })),
    );
    expect(got.map(({ path }) => path)).toEqual(
      chs.map((ch, i) => `${mustAt(folders, i).handle}.${ch.handle}`),
    );
    expect(retrievesOf(count, keys)).toHaveLength(1);
  });

  it("should compose the path of a watched single query again after a folder rename", async () => {
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const client = await connect();
    const live = client.channels.watch({ key: ch.key, includePath: true });
    let latest: channel.Channel | undefined;
    onTestFinished(
      live.onChange((c) => {
        if (query.isLive(c)) latest = c;
      }),
    );
    latest = await live.retrieve();
    expect(latest.path).toEqual(`${folder.handle}.${ch.handle}`);
    const renamed = id.create().toLowerCase();
    await remote.groups.dispatch(
      folder.key,
      group.set({ path: ["handle"], value: renamed }),
    );
    await expect.poll(() => latest?.path).toEqual(`${renamed}.${ch.handle}`);
  });
});
