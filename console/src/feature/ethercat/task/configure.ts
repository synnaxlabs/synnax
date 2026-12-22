// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  type ethercat,
  NotFoundError,
  type Synnax,
} from "@synnaxlabs/client";
import { deep, errors, unique } from "@synnaxlabs/x";

import { Device } from "@/feature/ethercat/device";
import { type CheckedConfig, checkSlaves } from "@/feature/ethercat/task/checks";
import {
  type EntryChannel,
  entryDataType,
  type EntryReadChannel,
  hasEntry,
  mappedChannels,
  type PDOType,
  type ReadChannel,
  usableEntries,
  type WriteChannel,
} from "@/feature/ethercat/task/types";
import { Device as PlatformDevice } from "@/platform/device";

type Channel = ReadChannel | WriteChannel;

type Slave = ethercat.slave.Slave;

export interface Slaves<C extends Channel> {
  slaves: Slave[];
  rack: number;
  channelsBySlaveKey: Map<string, Extract<C, EntryChannel>[]>;
}

/**
 * @returns a channel from create for each usable entry on the side of the slaves with
 * the keys, in bus order, or the empty channel on the first slave when they have none.
 * When the catalog of a slave describes some of its entries, only those can get a
 * channel, so status entries stay out of the task.
 */
export const createSlaveChannels = async <C extends Channel>(
  client: Synnax,
  keys: ethercat.slave.Key[],
  pdoType: PDOType,
  create: (slave: Slave, entry: ethercat.PDOEntry) => C,
  empty: C,
): Promise<C[]> => {
  const slaves = await client.ethercat.slaves.retrieve(keys);
  const masters = await client.ethercat.masters.retrieve(
    unique.unique(slaves.map(({ master }) => master)),
  );
  const slotOf = ({ key }: Slave): number => {
    const slot = masters.findIndex(({ slaves }) => slaves.includes(key));
    return slot === -1 ? Infinity : masters[slot].slaves.indexOf(key);
  };
  const channels = slaves
    .sort((a, b) => slotOf(a) - slotOf(b))
    .flatMap((slave) => {
      const described = (entry: ethercat.PDOEntry) =>
        Device.Settings.findInput(slave.settings, entry) != null;
      const usable = usableEntries(slave, pdoType);
      const entries = slave.pdos[pdoType].some(described)
        ? usable.filter(described)
        : usable;
      return entries.map((entry) => create(slave, entry));
    });
  return channels.length === 0 ? [{ ...empty, device: keys[0] }] : channels;
};

/**
 * Retrieves the slaves the channels use and runs the checks of the form on them, as a
 * deploy can start before the form loads the slaves.
 * @returns the slaves, their rack, and the enabled channels with an entry on each
 * slave.
 * @throws {NotFoundError} if a slave of a channel no longer exists.
 * @throws {Error} if the task cannot start on its slaves.
 */
export const retrieveSlaves = async <C extends Channel>(
  client: Synnax,
  pdoType: PDOType,
  config: CheckedConfig & { channels: C[] },
): Promise<Slaves<C>> => {
  const { channels } = config;
  const slaveKeys = unique.unique(
    channels.flatMap((ch) => (ch.device == null ? [] : [ch.device])),
  );
  // The deploy writes the bindings of each slave into its copy.
  const slaves = deep.copy(await client.ethercat.slaves.retrieve(slaveKeys));
  PlatformDevice.checkFound(slaveKeys, slaves);
  const onRack = await client.ethercat.slaves.retrieve({
    where: { rack: { eq: slaves[0].rack } },
    includeStatus: true,
  });
  checkSlaves(pdoType, config, slaves, onRack);
  const channelsBySlaveKey = new Map<string, Extract<C, EntryChannel>[]>();
  for (const slave of slaves)
    channelsBySlaveKey.set(
      slave.key,
      channels.filter(
        (ch): ch is Extract<C, EntryChannel> =>
          ch.device === slave.key && !ch.disabled && hasEntry(ch),
      ),
    );
  return { slaves, rack: slaves[0].rack, channelsBySlaveKey };
};

/**
 * @returns the startup parameters of each slave: a value for every field of each input
 * that an enabled channel reads, in the order of the slave's catalog. Values the task
 * held stay. A slave that other software sets up gets none.
 */
export const fillStartupParameters = (
  slaves: Slave[],
  channels: ReadChannel[],
  held: ethercat.SlaveStartupParameters[],
): ethercat.SlaveStartupParameters[] => {
  const filled: ethercat.SlaveStartupParameters[] = [];
  for (const slave of slaves) {
    if (Device.Setup.isShared(slave)) continue;
    const inputs = slave.settings?.channels ?? [];
    const entries = channels.filter(
      (ch): ch is EntryReadChannel =>
        hasEntry(ch) && !ch.disabled && ch.device === slave.key,
    );
    const prior = held.find((s) => s.device === slave.key)?.parameters ?? [];
    const parameters: ethercat.StartupParameter[] = [];
    for (const input of inputs)
      if (
        entries.some((e) =>
          input.entries.some((a) => Device.Settings.sameAddress(a, e)),
        )
      )
        parameters.push(...Device.Settings.fill(input.settings, prior).values);
    if (parameters.length > 0) filled.push({ device: slave.key, parameters });
  }
  return filled;
};

/** @returns the channels that hold the names, keyed by name. */
export const retrieveByName = async (
  client: Synnax,
  names: string[],
): Promise<Map<string, channel.Channel>> => {
  if (names.length === 0) return new Map();
  const found = await client.channels.retrieve({ name: names });
  return new Map(found.map((c) => [c.name, c]));
};

/**
 * @throws {Error} if a device other than the slave uses the identifier of the slave,
 * or if one of the other slaves binds a channel on an index channel of the orphans.
 */
const checkOrphansFree = async (
  client: Synnax,
  slave: Slave,
  orphans: channel.Channel[],
  others: Slave[],
): Promise<void> => {
  const holders = await Device.Identifier.retrieveHolders(client);
  const other = Device.Identifier.findClash(slave, holders);
  if (other != null) {
    const holder = { key: slave.key, name: slave.name, module: true };
    throw new Error(Device.Identifier.clashProblem(holder, other));
  }
  // Channels of an older release sit on an index channel, which one module writes.
  const indexes = new Set(orphans.map(({ index }) => index).filter((key) => key !== 0));
  const bound = unique.unique(others.flatMap(mappedChannels));
  if (indexes.size === 0 || bound.length === 0) return;
  const onIndex = new Set(
    (await client.channels.retrieve({ key: bound }))
      .filter((ch) => indexes.has(ch.index))
      .map(({ key }) => key),
  );
  const owner = others.find((s) => mappedChannels(s).some((key) => onIndex.has(key)));
  if (owner != null)
    throw new Error(
      `Module ${owner.name} uses the time channel of the old channels of module ` +
        `${slave.name}. Change the identifier of module ${slave.name}.`,
    );
};

/**
 * @returns the channels whose mapped Synnax channel is missing.
 * @throws {Error} if a mapped channel holds a different data type than its channel.
 */
export const findChannelsToCreate = async <C extends EntryChannel>(
  client: Synnax,
  channels: C[],
  channelOf: (ch: C) => number,
): Promise<C[]> => {
  const toCreate: C[] = [];
  for (const ch of channels) {
    const key = channelOf(ch);
    if (key === 0) {
      toCreate.push(ch);
      continue;
    }
    let existing: channel.Channel;
    try {
      existing = await client.channels.retrieve(key);
    } catch (e) {
      if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
      toCreate.push(ch);
      continue;
    }
    checkDataType(existing, entryDataType(ch));
  }
  return toCreate;
};

/** @throws {Error} if the channel holds a data type other than the one given. */
const checkDataType = (existing: channel.Channel, dataType: string): void => {
  const held = existing.dataType.toString();
  if (held !== dataType)
    throw new Error(
      `Channel ${existing.name} holds ${held} data, not ${dataType}. Set the data ` +
        `type to ${held}, or delete channel ${existing.name} so the task can create ` +
        "it again.",
    );
};

export interface BindOrphanedChannelsArgs<C extends EntryChannel> {
  client: Synnax;
  /** the slave that deploys the channels. */
  slave: Slave;
  /** the channels that have no Synnax channel yet. */
  channels: C[];
  /** the name deploying gives each channel's Synnax channel. */
  names: string[];
  /** @returns whether the user gave the name of the channel. */
  isNamed: (ch: C) => boolean;
  /** maps the channel to the Synnax channel with the key on the device. */
  bind: (ch: C, key: number) => void;
  /** @returns the data type the Synnax channel of the channel must hold. */
  getDataType?: (ch: C) => string;
}

/**
 * Binds each channel to the Synnax channel that a deleted slave left under its default
 * name. A default name holds the identifier of the slave. A name that the user gave can
 * be a live channel of another device, so no channel takes it back.
 *
 * @returns the channels that still need a Synnax channel.
 * @throws {Error} if a channel holds a name that the user gave, if a virtual channel
 * or a channel that a slave maps holds a default name, if an orphaned channel holds
 * another data type, or if another device can own it.
 */
export const bindOrphanedChannels = async <C extends EntryChannel>({
  client,
  slave,
  channels,
  names,
  isNamed,
  bind,
  getDataType = entryDataType,
}: BindOrphanedChannelsArgs<C>): Promise<C[]> => {
  const existing = await retrieveByName(client, names);
  if (existing.size === 0) return channels;
  const others = (await client.ethercat.slaves.retrieve({})).filter(
    ({ key }) => key !== slave.key,
  );
  const bound = new Set([slave, ...others].flatMap(mappedChannels));
  const orphans = channels.map((ch, i) => {
    const orphan = existing.get(names[i]);
    if (orphan == null) return null;
    if (isNamed(ch) || orphan.virtual || bound.has(orphan.key))
      throw new Error(
        `A channel named ${orphan.name} already exists. Give the channel another name.`,
      );
    checkDataType(orphan, getDataType(ch));
    bound.add(orphan.key);
    return orphan;
  });
  await checkOrphansFree(
    client,
    slave,
    orphans.filter((orphan) => orphan != null),
    others,
  );
  return channels.filter((ch, i) => {
    const orphan = orphans[i];
    if (orphan == null) return true;
    bind(ch, orphan.key);
    return false;
  });
};
