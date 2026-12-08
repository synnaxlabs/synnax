// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, device, rack, Synnax } from "@synnaxlabs/client";
import { deep, type record } from "@synnaxlabs/x";
import type { FC } from "react";
import type { z } from "zod";

import { Device } from "@/platform/device";
import type { Task } from "@/platform/task";

/** The channels that deploys made for the tasks on a device, which the next reuses. */
export interface Channels {
  read: Task.StoredChannels["read"];
  write: Record<string, channel.Key>;
}

/** The properties of a legacy device that bus tasks run on. */
export interface Properties extends record.Unknown, Channels {}

/** The device of a task as a deploy needs it, with the channels it stores. */
export interface Holder extends Channels {
  key: string;
  name: string;
  rack: rack.Key;
}

/** Reads and writes the channels that the deploys of a make keep on its devices. */
export interface ChannelStore<D> {
  /** Returns the channels that d, as a task form retrieved it, holds. */
  of: (d: D) => Channels;
  /** Retrieves the device with key and its channels. */
  retrieve: (client: Synnax, key: string) => Promise<Holder>;
  /** Writes the channels of holder that a deploy changed from before. */
  store: (client: Synnax, holder: Holder, before: Channels) => Promise<void>;
}

/** Returns the store of the channels that legacy devices keep in their properties. */
export const createDeviceChannels = <
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
>(
  schemas: device.DeviceSchemas<P, Make, Model>,
): ChannelStore<device.Device<P, Make, Model>> => ({
  of: ({ properties: { read, write } }) => ({ read, write }),
  retrieve: async (client, key) => {
    const { name, rack, properties } = await client.devices.retrieve({ key, schemas });
    return { key, name, rack, read: properties.read, write: properties.write };
  },
  store: async (client, { key, read, write }, before) => {
    const { properties } = await client.devices.retrieve({ key, schemas });
    const prior = { ...deep.copy(properties), ...deep.copy(before) };
    await Device.setProperties(
      client,
      { key, properties: { ...properties, read, write } },
      prior,
      schemas,
    );
  },
});

/** The channels that deploys made, as a typed record of a make stores them. */
export interface RecordChannels {
  reads: Channels["read"];
  writes: Record<string, { channel: channel.Key }>;
}

/** A typed record that bus tasks run on, such as a UDP socket. */
export interface TypedRecord extends RecordChannels {
  key: string;
  name: string;
  rack: rack.Key;
}

export interface CreateRecordChannelsParams<R extends TypedRecord> {
  retrieve: (client: Synnax, key: string) => Promise<R>;
  /** Replaces each map of the record with the key that changed holds. */
  set: (client: Synnax, key: string, changed: Partial<RecordChannels>) => Promise<void>;
}

const toChannels = ({ reads, writes }: RecordChannels): Channels => ({
  read: reads,
  write: Object.fromEntries(
    Object.entries(writes).map(([k, { channel }]) => [k, channel]),
  ),
});

const toWrites = (write: Channels["write"]): RecordChannels["writes"] =>
  Object.fromEntries(Object.entries(write).map(([k, channel]) => [k, { channel }]));

/**
 * Returns stored with the entries that changed from before to after, so the entries
 * that a concurrent deploy wrote survive.
 */
const merge = <V>(
  stored: Record<string, V>,
  before: Record<string, V>,
  after: Record<string, V>,
): Record<string, V> => {
  const kept = Object.entries(stored).filter(([k]) => !(k in before) || k in after);
  const changed = Object.entries(after).filter(([k, v]) => !deep.equal(before[k], v));
  return Object.fromEntries([...kept, ...changed]);
};

/**
 * Returns the store of the channels that a typed record keeps in its reads and writes.
 * A store re-reads the record and replaces only the maps that the deploy changed.
 */
export const createRecordChannels = <R extends TypedRecord>({
  retrieve,
  set,
}: CreateRecordChannelsParams<R>): ChannelStore<R> => ({
  of: toChannels,
  retrieve: async (client, key) => {
    const r = await retrieve(client, key);
    return { key, name: r.name, rack: r.rack, ...toChannels(r) };
  },
  store: async (client, { key, read, write }, before) => {
    const stored = toChannels(await retrieve(client, key));
    const reads = merge(stored.read, before.read, read);
    const writes = merge(stored.write, before.write, write);
    const changed: Partial<RecordChannels> = {};
    if (!deep.equal(reads, stored.read)) changed.reads = reads;
    if (!deep.equal(writes, stored.write)) changed.writes = toWrites(writes);
    if (Object.keys(changed).length > 0) await set(client, key, changed);
  },
});

/** The device module of a make whose tasks run on one device. */
export interface DeviceModule<
  D extends Pick<device.Device, "key" | "name" | "configured">,
> {
  /** Reads and writes the channels that deploys keep on the device. */
  channels: ChannelStore<D>;
  use: Device.WrapTaskFormParams<D>["use"];
  useConnectModal: Device.WrapTaskFormParams<D>["useConfigure"];
  useNoneSelected: () => Device.NoneSelectedParams;
  Select: FC;
}
