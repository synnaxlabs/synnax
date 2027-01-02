// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ethercat, Synnax } from "@synnaxlabs/client";
import { id, unique } from "@synnaxlabs/x";

import { Device } from "@/feature/ethercat/device";
import { type CheckedConfig, checkSlaves } from "@/feature/ethercat/task/checks";
import {
  type EntryReadChannel,
  hasEntry,
  type PDOType,
  type ReadChannel,
  usableEntries,
  type WriteChannel,
} from "@/feature/ethercat/task/types";
import { Device as PlatformDevice } from "@/platform/device";

type Channel = ReadChannel | WriteChannel;

type Slave = ethercat.slave.Slave;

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
 * @throws {NotFoundError} if a slave of a channel no longer exists.
 * @throws {Error} if the task cannot start on its slaves.
 */
export const retrieveSlaves = async (
  client: Synnax,
  pdoType: PDOType,
  config: CheckedConfig,
): Promise<Slave[]> => {
  const keys = unique.unique(
    config.channels.flatMap((ch) => (ch.device == null ? [] : [ch.device])),
  );
  const slaves = await client.ethercat.slaves.retrieve(keys);
  PlatformDevice.checkFound(keys, slaves);
  const onRack = await client.ethercat.slaves.retrieve({
    where: { rack: { eq: slaves[0].rack } },
    includeStatus: true,
  });
  checkSlaves(pdoType, config, slaves, onRack);
  return slaves;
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
    const prior = held.find((s) => s.device === slave.key);
    const values = prior?.parameters ?? [];
    const parameters: ethercat.StartupParameter[] = [];
    for (const input of inputs)
      if (
        entries.some((e) =>
          input.entries.some((a) => Device.Settings.sameAddress(a, e)),
        )
      )
        parameters.push(...Device.Settings.fill(input.settings, values).values);
    if (parameters.length > 0)
      filled.push({ key: prior?.key ?? id.create(), device: slave.key, parameters });
  }
  return filled;
};
