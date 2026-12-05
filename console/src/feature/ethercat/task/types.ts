// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, ethercat, type task } from "@synnaxlabs/client";
import { DataType, id, primitive } from "@synnaxlabs/x";
import { z } from "zod";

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
  .extend({
    channels: ethercat.readConfigZ.shape.channels
      .check(Task.validateEnabledChannel)
      .check(Task.validateChannelDevices)
      .check(validateEntries),
    sampleRate: z.number().positive(),
    streamRate: z.number().positive(),
  })
  .check(Task.validateStreamRate);

const readStatusDataZ = z
  .object({
    running: z.boolean(),
    message: z.string(),
    errors: z.array(z.object({ message: z.string(), path: z.string() })).optional(),
  })
  .nullish()
  .optional();

export const READ_SCHEMAS = {
  type: z.literal(READ_TYPE),
  config: readConfigZ,
  statusData: readStatusDataZ,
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

const writeStatusDataZ = z
  .object({
    running: z.boolean(),
    message: z.string(),
    errors: z.array(z.object({ message: z.string(), path: z.string() })).optional(),
  })
  .nullish()
  .optional();

export const WRITE_SCHEMAS = {
  type: z.literal(WRITE_TYPE),
  config: writeConfigZ,
  statusData: writeStatusDataZ,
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

/** @returns whether the read channel scales its samples. */
const isScaled = (ch: EntryReadChannel): boolean => ch.scale.type !== "none";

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

/**
 * @returns the data type of the entry of ch.
 * @throws {Error} if ch has no entry picked, which deploy validation rules out.
 */
export const entryDataType = (ch: EntryChannel): string => {
  if (ch.dataType == null) throw new Error(`Channel ${ch.key} has no entry picked`);
  return ch.dataType;
};

/** @returns the data type of the read channel's Synnax channel. */
export const readDataType = (ch: EntryReadChannel): string =>
  isScaled(ch) || ch.calibrated ? "float64" : entryDataType(ch);

/**
 * The data type of each Synnax channel that a slave maps, keyed by the channel. A
 * mapped channel that is absent was deleted.
 */
export type DataTypes = Map<number, string>;

/** @returns the samples of the entry that the read channel holds. */
const samplesOf = (ch: EntryReadChannel): ethercat.slave.Samples => {
  if (isScaled(ch)) return ch.calibrated ? "calibrated_scaled" : "scaled";
  return ch.calibrated ? "calibrated" : "raw";
};

const SCALED_SAMPLES: ethercat.slave.Samples[] = ["scaled", "calibrated_scaled"];

const CALIBRATED_SAMPLES: ethercat.slave.Samples[] = [
  "calibrated",
  "calibrated_scaled",
];

/** @returns whether the binding holds the samples of the read channel. */
const isReadBinding = (
  ch: EntryReadChannel,
  dataTypes: DataTypes,
): ((b: ethercat.slave.ReadBinding) => boolean) => {
  const at = isAt(ch);
  const samples = samplesOf(ch);
  const dataType = readDataType(ch);
  return (b) => at(b) && b.samples === samples && dataTypes.get(b.channel) === dataType;
};

/**
 * @returns the channel of the entry that holds the data type of the read channel, or 0.
 * Scaled and calibrated channels write float64 samples, so each maps to its own Synnax
 * channel.
 */
export const readChannelOf = (
  slave: Slave,
  ch: EntryReadChannel,
  dataTypes: DataTypes,
): number => slave.readBindings.find(isReadBinding(ch, dataTypes))?.channel ?? 0;

/**
 * Maps the read channel to the Synnax channel with the key on the slave, in place of
 * the channel that the entry held for the same samples. Adds the data type of the
 * channel to dataTypes.
 */
export const bindReadChannel = (
  slave: Slave,
  ch: EntryReadChannel,
  key: number,
  dataTypes: DataTypes,
): void => {
  const at = isAt(ch);
  const samples = samplesOf(ch);
  slave.readBindings = slave.readBindings.filter(
    (b) => !at(b) || b.samples !== samples,
  );
  const { index, subIndex } = ch;
  slave.readBindings.push({ index, subIndex, samples, channel: key });
  dataTypes.set(key, readDataType(ch));
};

/**
 * @returns the end that the name of the read channel takes: `_calibrated` or `_raw`
 * when it is scaled and a scaled channel of its entry has the other calibration, its
 * data type when it is unscaled and the first channel of its entry holds another type,
 * else nothing.
 */
export const readNameSuffix = (
  slave: Slave,
  ch: EntryReadChannel,
  dataTypes: DataTypes,
): string => {
  const at = isAt(ch);
  const bound = slave.readBindings.filter((b) => at(b) && dataTypes.has(b.channel));
  const scaled = (b: ethercat.slave.ReadBinding) => SCALED_SAMPLES.includes(b.samples);
  if (isScaled(ch)) {
    const calibrated = (b: ethercat.slave.ReadBinding) =>
      CALIBRATED_SAMPLES.includes(b.samples);
    if (!bound.some((b) => scaled(b) && calibrated(b) !== ch.calibrated)) return "";
    return ch.calibrated ? "_calibrated" : "_raw";
  }
  const first = bound.find((b) => !scaled(b));
  const dataType = readDataType(ch);
  return first != null && dataTypes.get(first.channel) !== dataType
    ? `_${dataType}`
    : "";
};

/** The Synnax channel of an output entry: its command or its state. */
type WriteRole = keyof Pick<ethercat.slave.WriteBinding, "command" | "state">;

/** @returns the channel that the slave maps for the role at the address, or 0. */
export const writeChannelOf = (
  slave: Slave,
  address: Device.Settings.Address,
  role: WriteRole,
): number => slave.writeBindings.find(isAt(address))?.[role] ?? 0;

/**
 * Maps the role at the address to the Synnax channel with the key on the slave. A new
 * binding holds no command until its command is mapped.
 */
export const bindWriteChannel = (
  slave: Slave,
  address: Device.Settings.Address,
  role: WriteRole,
  key: number,
): void => {
  let binding = slave.writeBindings.find(isAt(address));
  if (binding == null) {
    binding = { index: address.index, subIndex: address.subIndex, command: 0 };
    slave.writeBindings.push(binding);
  }
  binding[role] = key;
};

/** @returns every Synnax channel that the slave maps. */
export const mappedChannels = ({ readBindings, writeBindings }: Slave): number[] =>
  [
    ...readBindings.map(({ channel }) => channel),
    ...writeBindings.flatMap(({ command, state }) => [command, state ?? 0]),
  ].filter((key) => key !== 0);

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
    ...base,
    ...Task.READ_CHANNEL_OVERRIDE,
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
export const getEntryChannelName = (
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

/**
 * The name deploying the task gives a read channel: its own name, or a default. A
 * default name of a scaled channel ends in `_scaled`. The name then ends in what
 * readNameSuffix returns, unless it already ends in it.
 */
export const readChannelName = (
  slave: Slave,
  ch: EntryReadChannel,
  dataTypes: DataTypes,
): string =>
  Task.withSuffix(baseNameOf(slave, ch), readNameSuffix(slave, ch, dataTypes));

const baseNameOf = (slave: Slave, ch: EntryReadChannel): string => {
  if (primitive.isNonZero(ch.name)) return ch.name;
  const name = getEntryChannelName(slave.identifier, slave.pdos.inputs, ch);
  return isScaled(ch) ? `${name}_scaled` : name;
};

/** The channels that a deploy can take back for read channels. */
export interface TakeBack {
  /** The channels with the names that {@link readBaseNames} returns. */
  byName: Map<string, channel.Channel>;
  /** The channels that the bindings of every slave use. */
  bound: Set<channel.Key>;
}

/** Takes back no channel, as for the channels of a write task. */
export const NO_TAKE_BACK: TakeBack = { byName: new Map(), bound: new Set() };

/**
 * @returns the channel that a deploy of the read channel takes back, or undefined. An
 * unscaled channel with a generated name that changes the data type of its entry back
 * takes the entry's channel of that type, unless a binding uses that channel.
 */
export const takenBackChannel = (
  slave: Slave,
  ch: EntryReadChannel,
  dataTypes: DataTypes,
  { byName, bound }: TakeBack,
): channel.Channel | undefined => {
  if (isScaled(ch) || primitive.isNonZero(ch.name)) return undefined;
  if (readNameSuffix(slave, ch, dataTypes) === "") return undefined;
  const base = byName.get(baseNameOf(slave, ch));
  if (base == null || bound.has(base.key)) return undefined;
  return base.dataType.toString() === readDataType(ch) ? base : undefined;
};

/** @returns the name that deploying the read channel gives the channel it binds. */
export const deployedReadChannelName = (
  slave: Slave,
  ch: EntryReadChannel,
  dataTypes: DataTypes,
  takeBack: TakeBack,
): string =>
  takenBackChannel(slave, ch, dataTypes, takeBack)?.name ??
  readChannelName(slave, ch, dataTypes);

/**
 * @returns the generated names without a suffix of the unscaled channels that take
 * one.
 */
export const readBaseNames = (
  slave: Slave,
  channels: EntryReadChannel[],
  dataTypes: DataTypes,
): string[] =>
  channels
    .filter(
      (ch) =>
        !isScaled(ch) &&
        primitive.isZero(ch.name) &&
        readNameSuffix(slave, ch, dataTypes) !== "",
    )
    .map((ch) => baseNameOf(slave, ch));

/** The names deploying the task gives a write channel's command and state channels. */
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
