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

import type { Channels, ChannelStore } from "@/platform/bus/device";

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

/** The calls on the client that a typed channel store makes. */
export interface TypedChannelStoreConfig<A> {
  /** Retrieves the record with key. */
  retrieve: (client: Synnax, key: string) => Promise<StoredChannels>;
  /** Dispatches actions to the record with key, in one call. */
  dispatch: (client: Synnax, key: string, actions: A[]) => Promise<void>;
  /** Returns the action that sets the value at path. */
  set: (payload: { path: string[]; value: unknown }) => A;
  /** Returns the action that removes the entry with key from the map at path. */
  remove: (payload: { path: string[]; key: string }) => A;
}

const toKeys = (writes: Record<string, WriteChannel>): Record<string, channel.Key> =>
  Object.fromEntries(Object.entries(writes).map(([k, { channel }]) => [k, channel]));

/**
 * Returns the store of the channels that a typed record keeps in its reads and writes.
 * A store sets or removes only the entries that the deploy changed, one action for
 * each entry, so stores that overlap keep the entries of each other.
 */
export const createTypedChannelStore = <
  D extends { reads: Channels["read"]; writes: Record<string, WriteChannel> },
  A,
>({
  retrieve,
  dispatch,
  set,
  remove,
}: TypedChannelStoreConfig<A>): ChannelStore<D> => {
  const changes = <V>(
    field: string,
    before: Record<string, V>,
    after: Record<string, V>,
    toValue: (v: V) => unknown,
  ): A[] => {
    const actions: A[] = [];
    for (const key of new Set([...Object.keys(before), ...Object.keys(after)])) {
      const was = before[key] === undefined ? undefined : toValue(before[key]);
      const value = after[key] === undefined ? undefined : toValue(after[key]);
      if (deep.equal(was, value)) continue;
      if (value === undefined) actions.push(remove({ path: [field], key }));
      else actions.push(set({ path: [field, key], value }));
    }
    return actions;
  };
  return {
    of: ({ reads, writes }) => ({ read: reads, write: toKeys(writes) }),
    retrieve: async (client, key) => {
      const { name, rack, reads, writes } = await retrieve(client, key);
      return { key, name, rack, read: reads, write: toKeys(writes) };
    },
    store: async (client, { key, read, write }, before) => {
      const actions = [
        // The record stores no index: each channel holds its own.
        ...changes("reads", before.read, read, ({ channels }) => ({ channels })),
        ...changes("writes", before.write, write, (channel) => ({ channel })),
      ];
      if (actions.length > 0) await dispatch(client, key, actions);
    },
  };
};
