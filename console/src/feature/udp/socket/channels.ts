// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, udp } from "@synnaxlabs/client";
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
  writes: Record<string, udp.socket.WriteChannel>,
): Record<string, channel.Key> =>
  Object.fromEntries(Object.entries(writes).map(([k, { channel }]) => [k, channel]));

/** Returns the stored form of the command channel of each bound field. */
const toWrites = (
  keys: Record<string, channel.Key>,
): Record<string, udp.socket.WriteChannel> =>
  Object.fromEntries(Object.entries(keys).map(([k, channel]) => [k, { channel }]));

/** Returns the stored form of each read: the record stores no index. */
const toReads = (
  reads: Record<string, udp.socket.ReadChannels>,
): Record<string, udp.socket.ReadChannels> =>
  Object.fromEntries(
    Object.entries(reads).map(([k, { channels }]) => [k, { channels }]),
  );

/**
 * Keeps the channels of UDP task deploys in the reads and writes of the socket. A store
 * sets only the entries that the deploy changed onto the stored ones, so a concurrent
 * deploy of another task on the socket keeps its channels.
 */
export const CHANNELS: Bus.ChannelStore<udp.socket.Socket> = {
  of: ({ reads, writes }) => ({ read: reads, write: toKeys(writes) }),
  retrieve: async (client, key) => {
    const { name, rack, reads, writes } = await client.udp.sockets.retrieve({ key });
    return { key, name, rack, read: reads, write: toKeys(writes) };
  },
  store: async (client, { key, read, write }, before) => {
    const { reads, writes } = await client.udp.sockets.retrieve({ key });
    const nextReads = applyChanges(reads, toReads(before.read), toReads(read));
    const nextWrites = applyChanges(writes, toWrites(before.write), toWrites(write));
    const actions: udp.socket.Action[] = [];
    if (!deep.equal(reads, nextReads))
      actions.push(udp.socket.set({ path: ["reads"], value: nextReads }));
    if (!deep.equal(writes, nextWrites))
      actions.push(udp.socket.set({ path: ["writes"], value: nextWrites }));
    if (actions.length > 0) await client.udp.sockets.dispatch(key, actions);
  },
};
