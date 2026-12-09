// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, tcp } from "@synnaxlabs/client";
import { deep } from "@synnaxlabs/x";

import type { Bus } from "@/platform/bus";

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

/** Returns the command channel of each bound field, as the bus form holds them. */
const toKeys = (
  writes: Record<string, tcp.server.WriteChannel>,
): Record<string, channel.Key> =>
  Object.fromEntries(Object.entries(writes).map(([k, { channel }]) => [k, channel]));

/** Returns the stored form of the command channel of each bound field. */
const toWrites = (
  keys: Record<string, channel.Key>,
): Record<string, tcp.server.WriteChannel> =>
  Object.fromEntries(Object.entries(keys).map(([k, channel]) => [k, { channel }]));

/**
 * Keeps the channels of TCP task deploys in the reads and writes of the server. A store
 * sets only the entries that the deploy changed onto the stored ones, so a concurrent
 * deploy of another task on the server keeps its channels.
 */
export const CHANNELS: Bus.ChannelStore<tcp.server.Server> = {
  of: ({ reads, writes }) => ({ read: reads, write: toKeys(writes) }),
  retrieve: async (client, key) => {
    const { name, rack, reads, writes } = await client.tcp.servers.retrieve({ key });
    return { key, name, rack, read: reads, write: toKeys(writes) };
  },
  store: async (client, { key, read, write }, before) => {
    const { reads, writes } = await client.tcp.servers.retrieve({ key });
    const nextReads = applyChanges(reads, before.read, read);
    const nextWrites = applyChanges(writes, toWrites(before.write), toWrites(write));
    const actions: tcp.server.Action[] = [];
    if (!deep.equal(reads, nextReads))
      actions.push(tcp.server.set({ path: ["reads"], value: nextReads }));
    if (!deep.equal(writes, nextWrites))
      actions.push(tcp.server.set({ path: ["writes"], value: nextWrites }));
    if (actions.length > 0) await client.tcp.servers.dispatch(key, actions);
  },
};
