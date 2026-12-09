// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can, type channel, type Synnax } from "@synnaxlabs/client";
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

// pending holds the last store of each bus, so the stores of one Console run in turn.
const pending = new Map<string, Promise<void>>();

const storeOnce = async (
  client: Synnax,
  { key, read, write }: Bus.Holder,
  before: Bus.Channels,
): Promise<void> => {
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
  if (actions.length > 0) await client.can.buses.dispatch(key, actions);
};

/**
 * Keeps the channels of CAN task deploys in the reads and writes of the bus. A store
 * reads the bus and sets only the entries that the deploy changed onto the stored
 * ones. The stores of one Console on one bus run in turn. A set holds the whole reads
 * or writes, so stores from two Consoles that overlap can still lose one set.
 */
export const CHANNELS: Bus.ChannelStore<can.bus.Bus> = {
  of: ({ reads, writes }) => ({ read: reads, write: toKeys(writes) }),
  retrieve: async (client, key) => {
    const { name, rack, reads, writes } = await client.can.buses.retrieve({ key });
    return { key, name, rack, read: reads, write: toKeys(writes) };
  },
  store: async (client, holder, before) => {
    const { key } = holder;
    const prev = pending.get(key) ?? Promise.resolve();
    const next = prev
      .catch(() => {})
      .then(async () => await storeOnce(client, holder, before));
    pending.set(key, next);
    try {
      await next;
    } finally {
      if (pending.get(key) === next) pending.delete(key);
    }
  },
};
