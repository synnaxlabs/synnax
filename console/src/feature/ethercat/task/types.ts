// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, ethercat, task } from "@synnaxlabs/client";
import { DataType, id, primitive } from "@synnaxlabs/x";
import * as z from "zod";

import { Device } from "@/feature/ethercat/device";
import { READ_TYPE, WRITE_TYPE } from "@/feature/ethercat/types";
import { Task } from "@/platform/task";

export { PREFIX, READ_TYPE, slavesOf, WRITE_TYPE } from "@/feature/ethercat/types";

export type ReadChannel = ethercat.ReadChannel;

export const READ_CHANNEL_SCHEMAS = ethercat.READ_CHANNEL_SCHEMAS;

export type WriteChannel = ethercat.WriteChannel;

export const WRITE_CHANNEL_SCHEMAS = ethercat.WRITE_CHANNEL_SCHEMAS;

export type Channel = ReadChannel | WriteChannel;

type Slave = ethercat.slave.Slave;

const readConfigZ = ethercat.readConfigZ;

/** Reports each enabled channel on a device that has no entry picked. */
const validateEntries = ({ value: channels, issues }: z.core.ParsePayload<Channel[]>) =>
  channels.forEach((ch, i) => {
    if (ch.disabled || ch.device == null || ch.type !== "entry" || hasEntry(ch)) return;
    issues.push({
      continue: true,
      code: "custom",
      message: "Entry is required",
      path: [i],
      input: channels,
    });
  });

export const deployReadConfigZ = ethercat.readConfigZ
  .safeExtend({
    channels: ethercat.readConfigZ.shape.channels
      .check(Task.validateEnabledChannel)
      .check(Task.validateChannelDevices)
      .check(validateEntries),
    sampleRate: z.number().positive(),
    streamRate: z.number().positive(),
  })
  .check(task.validateReadConfigStreamRate);

export const READ_SCHEMAS = {
  type: z.literal(READ_TYPE),
  config: readConfigZ,
  statusData: Task.fieldErrorsZ.nullish(),
} as const satisfies task.Schemas;

export type ReadSchemas = typeof READ_SCHEMAS;

const writeConfigZ = ethercat.writeConfigZ;

export const deployWriteConfigZ = ethercat.writeConfigZ.extend({
  channels: ethercat.writeConfigZ.shape.channels
    .check(Task.validateEnabledChannel)
    .check(Task.validateChannelDevices)
    .check(validateEntries),
  stateRate: z.number().positive(),
  executionRate: z.number().positive(),
});

export const WRITE_SCHEMAS = {
  type: z.literal(WRITE_TYPE),
  config: writeConfigZ,
  statusData: Task.fieldErrorsZ.nullish(),
} as const satisfies task.Schemas;

export type WriteSchemas = typeof WRITE_SCHEMAS;

/**
 * @returns the keys of the Synnax channels that the read task config names, or none
 * when the config fails its schema.
 */
export const readChannelsOf = (config: unknown): channel.Key[] => {
  const parsed = READ_SCHEMAS.config.safeParse(config);
  if (!parsed.success) return [];
  return parsed.data.channels.map(({ channel }) => channel).filter(primitive.isNonZero);
};

/**
 * @returns the keys of the Synnax channels that the write task config names, or none
 * when the config fails its schema.
 */
export const writeChannelsOf = (config: unknown): channel.Key[] => {
  const parsed = WRITE_SCHEMAS.config.safeParse(config);
  if (!parsed.success) return [];
  return parsed.data.channels
    .flatMap(({ cmdChannel, stateChannel }) => [cmdChannel, stateChannel])
    .filter(primitive.isNonZero);
};

export type EntryReadChannel = ethercat.EntryReadChannel;

export type EntryWriteChannel = ethercat.EntryWriteChannel;

export type EntryChannel = EntryReadChannel | EntryWriteChannel;

/**
 * The side of the process image a task reaches: inputs for reads, outputs for writes.
 */
export type PDOType = "inputs" | "outputs";

/** Clears the entry of a copied channel, so the form requires a new pick. */
const ZERO_ENTRY = { index: 0, subIndex: 0, dataType: undefined } as const;

/** An entry channel with an entry picked, which sets its data type. */
export type PickedEntry<C extends Channel> = Extract<C, EntryChannel> & {
  dataType: string;
};

/** @returns whether the channel has an entry picked. */
export const hasEntry = <C extends Channel>(ch: C): ch is PickedEntry<C> =>
  ch.type === "entry" && ch.index !== 0 && ch.dataType != null;

/** The word for the direction of each side of the process image. */
export const DIRECTIONS: Record<PDOType, string> = {
  inputs: "input",
  outputs: "output",
};

/** @returns a key that is unique to the address among the entries of a slave. */
export const addressKey = ({ index, subIndex }: Device.Settings.Address): string =>
  `${index}_${subIndex}`;

const isAt =
  ({ index, subIndex }: Device.Settings.Address) =>
  (b: Device.Settings.Address): boolean =>
    b.index === index && b.subIndex === subIndex;

const isScaled = (ch: EntryReadChannel): boolean => ch.scale != null;

/**
 * @returns whether the Driver turns the samples of the input entry at the address into
 * physical values: the slave sends integers there, and its catalog calibrates them.
 */
export const isCalibrated = (
  { pdos, settings }: Pick<Slave, "pdos" | "settings">,
  address: Device.Settings.Address,
): boolean => {
  const entry = entryAt(pdos.inputs, address);
  if (entry == null || !new DataType(entry.dataType).isInteger) return false;
  const at = isAt(address);
  const input = Device.Settings.findInput(settings, address);
  return input?.entries.some((e) => at(e) && e.calibration != null) === true;
};

/** @returns the entries of a slave with each address listed once. */
const uniqueEntries = (entries: ethercat.PDOEntry[]): ethercat.PDOEntry[] => {
  const seen = new Set<string>();
  return entries.filter((entry) => {
    const key = addressKey(entry);
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
};

/**
 * @returns the entries of the slave that a channel can use: one per address, without
 * the inputs that only another program reads.
 */
export const usableEntries = (
  props: Pick<Slave, "pdos" | "settings">,
  pdoType: PDOType,
): ethercat.PDOEntry[] =>
  uniqueEntries(props.pdos[pdoType]).filter(
    (e) => pdoType === "outputs" || Device.Setup.onlyReaderOf(props, e) == null,
  );

/** @returns the entry at the address, or undefined if the slave has none there. */
export const entryAt = (
  entries: ethercat.PDOEntry[],
  address: Device.Settings.Address,
): ethercat.PDOEntry | undefined => entries.find(isAt(address));

/** @returns the entry label, e.g. "Channel 2 › Input", or the name alone. */
export const getEntryLabel = ({ name, pdoName }: ethercat.PDOEntry): string =>
  pdoName == null || pdoName === "" ? name : `${pdoName} › ${name}`;

/**
 * @returns the error for a channel whose entry name matches no single entry, listing
 * the entries on the slave that carry the name.
 */
export const getUnresolvedMessage = (
  pdo: string,
  { name, pdos }: Pick<Slave, "name" | "pdos">,
  pdoType: PDOType,
): string => {
  const direction = DIRECTIONS[pdoType];
  const matches = uniqueEntries(pdos[pdoType])
    .filter((e) => e.name === pdo)
    .map(ethercat.formatEntry);
  const slave = `on module ${name}`;
  let found: string;
  if (matches.length === 0) found = `no ${direction} entry ${slave}`;
  else if (matches.length === 1) found = `${direction} entry ${matches[0]} ${slave}`;
  else found = `more than one ${direction} entry ${slave}: ${matches.join(", ")}`;
  return `'${pdo}' matches ${found}. Pick an entry.`;
};

/**
 * Creates a new read channel on the slave of the channel to copy, the last channel when
 * none is given.
 */
export const createReadChannel = (
  channels: ReadChannel[],
  copy?: string,
): ReadChannel => {
  const base: Partial<ReadChannel> = Task.channelToCopy(channels, copy) ?? {};
  return READ_CHANNEL_SCHEMAS.entry.parse({
    ...Task.unbindRead(base),
    name: "",
    ...ZERO_ENTRY,
    type: "entry",
    key: id.create(),
  });
};

/** @returns a read channel bound to an entry of the slave with the given key. */
export const createEntryReadChannel = (
  device: string,
  { index, subIndex, dataType }: ethercat.PDOEntry,
): EntryReadChannel =>
  READ_CHANNEL_SCHEMAS.entry.parse({
    type: "entry",
    device,
    index,
    subIndex,
    dataType,
  });

/** @returns a write channel bound to an entry of the slave with the given key. */
export const createEntryWriteChannel = (
  device: string,
  { index, subIndex, dataType }: ethercat.PDOEntry,
): EntryWriteChannel =>
  WRITE_CHANNEL_SCHEMAS.entry.parse({
    type: "entry",
    device,
    index,
    subIndex,
    dataType,
  });

/**
 * Creates a new write channel on the slave of the channel to copy, the last channel
 * when none is given.
 */
export const createWriteChannel = (
  channels: WriteChannel[],
  copy?: string,
): WriteChannel => {
  const base: Partial<WriteChannel> = Task.channelToCopy(channels, copy) ?? {};
  return WRITE_CHANNEL_SCHEMAS.entry.parse({
    ...base,
    ...Task.WRITE_CHANNEL_OVERRIDE,
    ...ZERO_ENTRY,
    type: "entry",
    name: "",
    stopValue: 0,
    key: id.create(),
  });
};

/** @returns the short label of a channel's entry for lists and titles. */
export const getPortLabel = (ch: Channel): string => {
  if (ch.type === "unresolved") return ch.pdo;
  if (!hasEntry(ch)) return "No entry";
  return ethercat.formatAddress(ch);
};

/**
 * @returns a valid Synnax channel name for the entry at the address on a slave. The
 * entry name alone is used when it is unique among the slave's entries; otherwise the
 * PDO name, or the address when the slave has no PDO name, tells it apart.
 * @throws {Error} if the slave has no entry at the address.
 */
const getEntryChannelName = (
  identifier: string,
  entries: ethercat.PDOEntry[],
  address: Device.Settings.Address,
): string => {
  const entry = entryAt(entries, address);
  if (entry == null)
    throw new Error(`The module has no entry at ${ethercat.formatAddress(address)}`);
  let part: string;
  if (uniqueEntries(entries).filter((e) => e.name === entry.name).length === 1)
    part = entry.name;
  else if (entry.pdoName != null && entry.pdoName !== "")
    part = `${entry.pdoName}_${entry.name}`;
  else {
    const hex = ethercat.formatAddress(address).slice(2).replace(":", "_");
    part = `${entry.name}_${hex}`;
  }
  return channel.escapeInvalidName(`${identifier}_${part}`);
};

/** @returns the name that a read channel asks for: its own, or the default one. */
export const readChannelName = (slave: Slave, ch: EntryReadChannel): string => {
  if (primitive.isNonZero(ch.name)) return ch.name;
  const name = getEntryChannelName(slave.identifier, slave.pdos.inputs, ch);
  return isScaled(ch) ? `${name}_scaled` : name;
};

/** The names that a write channel asks for its command and state channels. */
export const writeChannelNames = (
  slave: Slave,
  ch: EntryWriteChannel,
): { cmd: string; state: string } => {
  const base = getEntryChannelName(slave.identifier, slave.pdos.outputs, ch);
  return {
    cmd: primitive.isNonZero(ch.cmdChannelName) ? ch.cmdChannelName : `${base}_cmd`,
    state: primitive.isNonZero(ch.stateChannelName)
      ? ch.stateChannelName
      : `${base}_state`,
  };
};
