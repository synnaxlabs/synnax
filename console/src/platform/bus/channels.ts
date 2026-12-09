// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, rack, Synnax } from "@synnaxlabs/client";
import { deep } from "@synnaxlabs/x";

import type { ChannelStore, Channels } from "@/platform/bus/device";

/** The command channel of a bound field, as a typed record stores it. */
export interface WriteChannel {
  channel: channel.Key;
}

/** The channels that a typed record, such as a serial port, keeps for its deploys. */
export interface StoredChannels {
  name: string;
  rack: rack.Key;
  reads: Channels["read"];
  writes: Record<string, WriteChannel>;
}

/** The maps of a typed record that a store sets. */
export interface ChannelChanges {
  reads?: Channels["read"];
  writes?: Record<string, WriteChannel>;
}

/** The calls on the client that a typed channel store makes. */
export interface TypedChannelStoreConfig {
  /** Retrieves the record with key. */
  retrieve: (client: Synnax, key: string) => Promise<StoredChannels>;
  /** Sets the maps in changes on the record with key, in one dispatch. */
  set: (client: Synnax, key: string, changes: ChannelChanges) => Promise<void>;
}

/** Returns base with the keys whose values changed from before to after applied. */
const applyChanges = <V>(
  base: Record<string, V>,
  before: Record<string, V>,
  after: Record<string, V>,
): Record<string, V> => {
  const next = { ...base };
  for (const key of new Set([...Object.keys(before), ...Object.keys(after)])) {
    if (deep.equal(before[key], after[key])) continue;
    if (key in after) next[key] = after[key];
    else delete next[key];
  }
  return next;
};

const toKeys = (writes: Record<string, WriteChannel>): Record<string, channel.Key> =>
  Object.fromEntries(Object.entries(writes).map(([k, { channel }]) => [k, channel]));

const toWrites = (keys: Record<string, channel.Key>): Record<string, WriteChannel> =>
  Object.fromEntries(Object.entries(keys).map(([k, channel]) => [k, { channel }]));

/**
 * Returns the store of the channels that a typed record keeps in its reads and writes.
 * A store reads the record and sets only the entries that the deploy changed onto the
 * stored ones. The stores of one window on one record run in turn. A set holds the
 * whole reads or writes, so stores from two windows or Consoles that overlap can lose a
 * set.
 */
export const createTypedChannelStore = <
  D extends { reads: Channels["read"]; writes: Record<string, WriteChannel> },
>({
  retrieve,
  set,
}: TypedChannelStoreConfig): ChannelStore<D> => {
  const pending = new Map<string, Promise<void>>();
  const storeOnce = async (
    client: Synnax,
    key: string,
    { read, write }: Channels,
    before: Channels,
  ): Promise<void> => {
    const { reads, writes } = await retrieve(client, key);
    const nextReads = applyChanges(reads, before.read, read);
    const nextWrites = applyChanges(writes, toWrites(before.write), toWrites(write));
    const changes: ChannelChanges = {};
    if (!deep.equal(reads, nextReads)) changes.reads = nextReads;
    if (!deep.equal(writes, nextWrites)) changes.writes = nextWrites;
    if (changes.reads != null || changes.writes != null)
      await set(client, key, changes);
  };
  return {
    of: ({ reads, writes }) => ({ read: reads, write: toKeys(writes) }),
    retrieve: async (client, key) => {
      const { name, rack, reads, writes } = await retrieve(client, key);
      return { key, name, rack, read: reads, write: toKeys(writes) };
    },
    store: async (client, holder, before) => {
      const { key } = holder;
      const next = (pending.get(key) ?? Promise.resolve())
        // The earlier caller gets its own error, so it must not block this store.
        .catch(() => {})
        .then(async () => await storeOnce(client, key, holder, before));
      pending.set(key, next);
      try {
        await next;
      } finally {
        if (pending.get(key) === next) pending.delete(key);
      }
    },
  };
};
