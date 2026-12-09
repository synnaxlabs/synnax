// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can, type channel } from "@synnaxlabs/client";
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

const toKeys = (
  writes: Record<string, can.bus.WriteChannel>,
): Record<string, channel.Key> =>
  Object.fromEntries(Object.entries(writes).map(([k, { channel }]) => [k, channel]));

const toWriteChannels = (
  write: Record<string, channel.Key>,
): Record<string, can.bus.WriteChannel> =>
  Object.fromEntries(Object.entries(write).map(([k, channel]) => [k, { channel }]));

// The number of sets that a store sends before it stops racing other deploys.
const MAX_SETS = 5;

/**
 * Keeps the channels of CAN task deploys in the reads and writes of the bus. A store
 * reads the bus and sets only the entries that the deploy changed onto the stored
 * ones. A set holds the whole reads or writes, so a concurrent deploy can erase it: the
 * store reads the bus again after each set, and sets again until its entries hold.
 */
export const CHANNELS: Bus.ChannelStore<can.bus.Bus> = {
  of: ({ reads, writes }) => ({ read: reads, write: toKeys(writes) }),
  retrieve: async (client, key) => {
    const { name, rack, reads, writes } = await client.can.buses.retrieve({ key });
    return { key, name, rack, read: reads, write: toKeys(writes) };
  },
  store: async (client, { key, read, write }, before) => {
    for (let sets = 0; ; sets++) {
      const { reads, writes } = await client.can.buses.retrieve({ key });
      const nextReads = applyChanges(reads, before.read, read);
      const nextWrites = applyChanges(
        writes,
        toWriteChannels(before.write),
        toWriteChannels(write),
      );
      const actions: can.bus.Action[] = [];
      if (!deep.equal(reads, nextReads))
        actions.push(can.bus.set({ path: ["reads"], value: nextReads }));
      if (!deep.equal(writes, nextWrites))
        actions.push(can.bus.set({ path: ["writes"], value: nextWrites }));
      if (actions.length === 0) return;
      if (sets === MAX_SETS)
        throw new Error(
          `Other deploys kept changing the channels of CAN bus ${key}. Deploy again.`,
        );
      await client.can.buses.dispatch(key, actions);
    }
  },
};
