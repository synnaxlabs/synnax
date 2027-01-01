// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type destructor,
  id,
  observe,
  type record,
  Series,
  sleep,
  TimeSpan,
} from "@synnaxlabs/x";
import { expect, onTestFinished } from "vitest";
import * as z from "zod";

import type Synnax from "@/client";
import { framer } from "@/framer";
import { query } from "@/query";
import { resource } from "@/resource";
import { countRequests, createTestClient } from "@/testutil/client";
import { waitForStreamLive } from "@/testutil/connection";
import { PushStreamer } from "@/testutil/streamer";

const FENCE_CHANNEL = "testutil_fence";

export interface StreamedCache {
  cache: query.Cache;
  /** Streams the frame, and resolves once the cache applied it. */
  push: (frame: framer.Frame) => Promise<void>;
}

/**
 * Creates a cache whose change stream delivers the frames a spec pushes, with no Core.
 * Closes the cache when the test finishes.
 */
export const createStreamedCache = (): StreamedCache => {
  const stream = new PushStreamer();
  const cache = new query.Cache({ openStreamer: async () => stream });
  onTestFinished(async () => await cache.close());
  let fence = Promise.withResolvers<void>();
  // The cache applies frames in order, so this one follows the frame of the push.
  cache.listen({
    channel: FENCE_CHANNEL,
    records: "fences",
    schema: z.string(),
    onChange: () => fence.resolve(),
  });
  const push = async (frame: framer.Frame): Promise<void> => {
    fence = Promise.withResolvers<void>();
    stream.push(frame);
    stream.push(new framer.Frame({ [FENCE_CHANNEL]: new Series(["fence"]) }));
    await fence.promise;
  };
  return { cache, push };
};

/** Asserts the cached answer is live (present and not deleted) and returns it. */
export const expectLive = <D extends query.Data>(
  value: query.Cached<D> | undefined,
): D => {
  if (query.isLive<D>(value)) return value;
  const got = query.Deleted.matches<D>(value)
    ? `a deletion at ${value.deletedAt.toString()}`
    : "undefined";
  throw new Error(`expected a live cached answer, got ${got}`);
};

/** Asserts the cached answer is a deletion and returns it. */
export const expectDeleted = <D extends query.Data>(
  value: query.Cached<D> | undefined,
): query.Deleted<D> => {
  if (!query.Deleted.matches<D>(value)) throw new Error("expected a deleted answer");
  return value;
};

/**
 * Resolves once the cache of the client applied each change that the Core committed
 * before the call. Another client renames a rack, and the client waits for the rename
 * to reach it through its change stream, which applies changes in commit order. It
 * waits with no time limit but the test timeout, since a browser can stall for several
 * seconds.
 */
export const waitForEarlierChanges = async (client: Synnax): Promise<void> => {
  const { key } = await client.racks.create({ name: "Change fence" });
  const name = `Change fence ${id.create()}`;
  const fence = client.racks.watch(key);
  const off = fence.onChange(() => {});
  try {
    await createTestClient().racks.rename(key, name);
    await observe.until(
      fence,
      () => fence.getCached(),
      (cached) => query.isLive(cached) && cached.name === name,
    );
  } finally {
    off();
  }
};

/**
 * Watches the resource search and keeps the list subscribed until the test finishes.
 * Resolves once the list holds its first fetch and the client's change stream is live,
 * so the stream delivers each later change to the list.
 */
export const subscribeSearch = async (
  client: Synnax,
  params: resource.SearchParams,
): Promise<query.list.List<resource.Resource, string>> => {
  const list = client.resources.watch(params);
  onTestFinished(list.onChange(() => {}));
  await list.retrieve();
  await waitForStreamLive(client.connection);
  return list;
};

/**
 * Subscribes to a search for the record with the id and the name, renames the record
 * through rename, and waits until the search shows the new name.
 */
export const expectSearchRename = async (
  client: Synnax,
  id: resource.ID,
  name: string,
  rename: (name: string) => Promise<unknown>,
): Promise<void> => {
  const params = { searchTerm: name, types: [id.type] };
  expect(await client.resources.search(params)).toHaveLength(1);
  const list = await subscribeSearch(client, params);
  const renamed = `${name} renamed`;
  await rename(renamed);
  const key = resource.idToString(id);
  await expect
    .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
    .toBe(renamed);
};

interface NameOrder {
  field: "name";
  descending: boolean;
}

/** The part of a resource client that {@link namesInOrder} uses. */
interface NameWatcher {
  watch: (params: { where: { name: { in: string[] } }; order?: NameOrder }) => {
    onChange: (handler: () => void) => destructor.Destructor;
    retrieve: () => Promise<unknown>;
    getCached: () => { records: Array<{ name: string }> } | undefined;
  };
}

/**
 * Watches a live list of the records with the names, creates them, and returns their
 * names in the order that the list holds them. Each name gets a unique prefix, so the
 * list holds no records of other specs. The result leaves the prefix out.
 * @param client - The client that watches and creates the records.
 * @param resource - Returns the resource client to watch.
 * @param create - Creates the records with the prefixed names.
 */
export const namesInOrder = async (
  client: Synnax,
  resource: (client: Synnax) => NameWatcher,
  create: (client: Synnax, names: string[]) => Promise<unknown>,
  names: string[],
  order?: NameOrder,
): Promise<string[]> => {
  await client.connect();
  await waitForStreamLive(client.connection);
  const prefix = id.create();
  const prefixed = names.map((name) => `${prefix}${name}`);
  const list = resource(client).watch({ where: { name: { in: prefixed } }, order });
  const close = list.onChange(() => {});
  try {
    await list.retrieve();
    await create(client, prefixed);
    const held = () =>
      list.getCached()?.records.map(({ name }) => name.slice(prefix.length)) ?? [];
    await expect.poll(() => held().length).toBe(names.length);
    return held();
  } finally {
    close();
  }
};

/** A record that a list can read with its uses. */
interface UsesRecord {
  key: record.Key;
  uses?: unknown[];
}

export interface UsesFetchSpec<D extends UsesRecord> {
  /** The retrieve route of the records, such as "/secret/retrieve". */
  route: string;
  /** Watches the records that the list with uses matches, with their uses. */
  watchMatched: (client: Synnax) => query.list.List<D, unknown>;
  /** Watches the foreign record, which the list with uses does not match. */
  watchForeign: (client: Synnax) => query.list.List<D, unknown>;
  /** Creates a record that the list with uses matches, and returns its key. */
  createMatched: () => Promise<record.Key>;
  /** Creates the foreign record, and returns its key. */
  createForeign: () => Promise<record.Key>;
}

/**
 * Checks that a list that reads uses fetches again only for a record it matches: a
 * foreign record that another list holds starts no fetch of uses, and a matched record
 * lands in the list with its uses. Each create runs from a client other than the one
 * that watches. Run the spec with `RECONCILE_RETRY`.
 */
export const expectUsesFetchOnlyOnMatch = async <D extends UsesRecord>({
  route,
  watchMatched,
  watchForeign,
  createMatched,
  createForeign,
}: UsesFetchSpec<D>): Promise<void> => {
  const client = createTestClient();
  await waitForStreamLive(client.connection);
  const list = watchMatched(client);
  const foreign = watchForeign(client);
  for (const l of [list, foreign]) onTestFinished(l.onChange(() => {}));
  await list.retrieve();
  await foreign.retrieve();
  const count = await countRequests(client);
  const foreignKey = await createForeign();
  await expect
    .poll(() => foreign.getCached()?.records.map(({ key }) => key))
    .toEqual([foreignKey]);
  // Past the debounce of a refetch that the foreign record could start.
  await sleep.sleep(TimeSpan.milliseconds(250));
  const listFetches = count
    .to(route)
    .filter((req) => (req as { includeUses?: boolean }).includeUses === true);
  expect(listFetches).toHaveLength(0);
  const key = await createMatched();
  await expect
    .poll(() => list.getCached()?.records.map(({ key, uses }) => ({ key, uses })))
    .toEqual([{ key, uses: [] }]);
};
