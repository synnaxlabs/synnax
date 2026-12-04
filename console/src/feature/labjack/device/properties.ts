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
  type device,
  labjack,
  type rack,
  type Synnax,
} from "@synnaxlabs/client";
import { deep, patch, primitive } from "@synnaxlabs/x";

import { useByKey, useRetrieve } from "@/feature/labjack/device/queries";
import { type Properties, SCHEMAS } from "@/feature/labjack/device/types";
import { FLAGS } from "@/flags";
import { Device as PlatformDevice } from "@/platform/device";

/** A LabJack device that a task configures, with its channels as generic properties. */
export interface Target {
  key: device.Key;
  name: string;
  rack: rack.Key;
  configured: boolean;
  properties: Properties;
}

const retrieveGeneric = async (client: Synnax, key: device.Key): Promise<Target> => {
  const { name, rack, configured, properties } = await client.devices.retrieve({
    key,
    schemas: SCHEMAS,
  });
  return { key, name, rack, configured: configured ?? false, properties };
};

const writeGeneric = async (
  client: Synnax,
  key: device.Key,
  before: Properties,
  after: Properties,
): Promise<void> =>
  await PlatformDevice.setProperties(
    client,
    { key, properties: after },
    before,
    SCHEMAS,
  );

const toPair = ({
  command,
  state,
}: channel.CommandStatePair): PlatformDevice.CommandStatePair => ({
  command,
  state: state ?? 0,
});

const fromPair = ({
  command,
  state,
}: PlatformDevice.CommandStatePair): channel.CommandStatePair => ({
  command,
  state: primitive.isZero(state) ? undefined : state,
});

const mapValues = <A, B>(
  record: Partial<Record<string, A>>,
  f: (value: A) => B,
): Record<string, B> =>
  Object.fromEntries(
    Object.entries(record).flatMap(([k, v]) => (v == null ? [] : [[k, f(v)]])),
  );

const identity = <V>(value: V): V => value;

const orAbsent = (key: channel.Key): channel.Key | undefined =>
  primitive.isZero(key) ? undefined : key;

const toProperties = ({
  identifier,
  readIndex,
  writeStateIndex,
  ports,
}: labjack.device.Device): Properties => ({
  identifier,
  readIndex: readIndex ?? 0,
  thermocoupleIndex: 0,
  writeStateIndex: writeStateIndex ?? 0,
  AI: { channels: mapValues(ports.analogInput, identity) },
  AO: { channels: mapValues(ports.analogOutput, toPair) },
  DI: { channels: mapValues(ports.digitalInput, identity) },
  DO: { channels: mapValues(ports.digitalOutput, toPair) },
});

// A pair gets its command channel after its state channel, so a configure that fails
// between the two leaves a pair with no command, which the typed table refuses.
const commanded = (
  pairs: Record<string, PlatformDevice.CommandStatePair>,
): Record<string, channel.CommandStatePair> =>
  mapValues(
    Object.fromEntries(
      Object.entries(pairs).filter(([, { command }]) => !primitive.isZero(command)),
    ),
    fromPair,
  );

const FIRST_MUX80_PORT = 48;

const isMux80Port = (port: string): boolean =>
  Number(port.replace("AIN", "")) >= FIRST_MUX80_PORT;

const mapsMux80Port = (analogInput: Record<string, channel.Key>): boolean =>
  Object.keys(analogInput).some(isMux80Port);

// The T7 pins that address an attached Mux80.
const MUX80_ADDRESS_LINES = ["DIO20", "DIO21", "DIO22"];

const mapsAddressLine = ({ DI, DO }: Properties): boolean =>
  MUX80_ADDRESS_LINES.some((line) => line in DI.channels || line in DO.channels);

const toTyped = (
  stored: labjack.device.Device,
  properties: Properties,
): labjack.device.Device => {
  const { readIndex, writeStateIndex, AI, AO, DI, DO } = properties;
  return {
    ...stored,
    readIndex: orAbsent(readIndex),
    writeStateIndex: orAbsent(writeStateIndex),
    ports: labjack.device.portsZ.parse({
      ...stored.ports,
      ...(stored.ports.model === "t7" && {
        mux80Attached:
          mapsMux80Port(AI.channels) ||
          (stored.ports.mux80Attached && !mapsAddressLine(properties)),
      }),
      analogInput: AI.channels,
      analogOutput: commanded(AO.channels),
      digitalInput: DI.channels,
      digitalOutput: commanded(DO.channels),
    }),
  };
};

const PIN_KINDS = ["AI", "DI", "DO"] as const;

// A T4 reads AIN4 to AIN11 on the pins of DIO4 to DIO11.
const pinOf = (model: labjack.device.Model, port: string): string => {
  const n = Number(port.replace("AIN", ""));
  return model === "t4" && port.startsWith("AIN") && n >= 4 && n <= 11
    ? `DIO${n}`
    : port;
};

/**
 * Removes from after the ports of other kinds whose pins a port that after newly maps
 * also uses, since the typed table refuses a pin with two roles. The latest configure
 * takes the pin. On a T7, a newly mapped Mux80 port takes the Mux80 address lines that
 * after does not newly map, and a newly mapped address line takes the pins of the
 * Mux80 ports, so the Core refuses only a write that newly maps both.
 */
const releasePins = (
  model: labjack.device.Model,
  before: Properties,
  after: Properties,
): Properties => {
  const claimed = new Map<string, (typeof PIN_KINDS)[number]>();
  PIN_KINDS.forEach((kind) =>
    Object.keys(after[kind].channels).forEach((port) => {
      if (!(port in before[kind].channels)) claimed.set(pinOf(model, port), kind);
    }),
  );
  const newMux80 = [...claimed].some(
    ([pin, kind]) => kind === "AI" && isMux80Port(pin),
  );
  const newLine = MUX80_ADDRESS_LINES.some((line) => claimed.has(line));
  const freesMux80 = model === "t7" && newLine && !newMux80;
  if (model === "t7" && !freesMux80 && mapsMux80Port(after.AI.channels))
    MUX80_ADDRESS_LINES.forEach((line) => {
      if (!claimed.has(line)) claimed.set(line, "AI");
    });
  const keep = <V>(kind: (typeof PIN_KINDS)[number], channels: Record<string, V>) =>
    Object.fromEntries(
      Object.entries(channels).filter(([port]) => {
        if (freesMux80 && kind === "AI" && isMux80Port(port)) return false;
        const owner = claimed.get(pinOf(model, port));
        return owner == null || owner === kind;
      }),
    );
  return {
    ...after,
    AI: { channels: keep("AI", after.AI.channels) },
    DI: { channels: keep("DI", after.DI.channels) },
    DO: { channels: keep("DO", after.DO.channels) },
  };
};

const retrieveTyped = async (client: Synnax, key: device.Key): Promise<Target> => {
  const dev = await client.labjack.devices.retrieve({ key });
  const { name, rack, identifier } = dev;
  return {
    key,
    name,
    rack,
    configured: identifier !== "",
    properties: toProperties(dev),
  };
};

/** Applies the changes from before to after onto stored, and keeps other keys. */
const mergeMap = <V>(
  stored: Record<string, V>,
  before: Record<string, V>,
  after: Record<string, V>,
): Record<string, V> => {
  const merged = { ...stored };
  Object.keys(before).forEach((k) => {
    if (!(k in after)) delete merged[k];
  });
  Object.entries(after).forEach(([k, v]) => {
    if (!deep.equal(v, before[k])) merged[k] = v;
  });
  return merged;
};

const pick = (stored: channel.Key, before: channel.Key, after: channel.Key) =>
  after === before ? stored : after;

const merge = (s: Properties, b: Properties, a: Properties): Properties => ({
  ...a,
  readIndex: pick(s.readIndex, b.readIndex, a.readIndex),
  writeStateIndex: pick(s.writeStateIndex, b.writeStateIndex, a.writeStateIndex),
  AI: { channels: mergeMap(s.AI.channels, b.AI.channels, a.AI.channels) },
  AO: { channels: mergeMap(s.AO.channels, b.AO.channels, a.AO.channels) },
  DI: { channels: mergeMap(s.DI.channels, b.DI.channels, a.DI.channels) },
  DO: { channels: mergeMap(s.DO.channels, b.DO.channels, a.DO.channels) },
});

const PORT_FIELDS = [
  "mux80Attached",
  "analogInput",
  "analogOutput",
  "digitalInput",
  "digitalOutput",
] as const;

const writeTyped = async (
  client: Synnax,
  key: device.Key,
  before: Properties,
  after: Properties,
): Promise<void> => {
  const stored = await client.labjack.devices.retrieve({ key });
  const merged = merge(toProperties(stored), before, after);
  const next = toTyped(stored, releasePins(stored.model, before, merged));
  const schema = labjack.device.deviceZ;
  const actions = patch.diff(schema, stored, { ...next, ports: stored.ports });
  // The Core sets a port map only as a whole, so one set writes each changed map.
  const storedPorts: Record<string, unknown> = stored.ports;
  const nextPorts: Record<string, unknown> = next.ports;
  PORT_FIELDS.forEach((field) => {
    if (deep.equal(storedPorts[field], nextPorts[field])) return;
    const path = ["ports", field];
    actions.push({
      type: "set",
      set: {
        path,
        value: nextPorts[field],
        guards: patch.guards(schema, path, stored),
      },
    });
  });
  if (actions.length === 0) return;
  await client.labjack.devices.dispatch(
    key,
    actions.map((a) => patch.camelToSnake(a, { schema, data: stored })),
  );
};

/**
 * Retrieves the device that a task configures. Reads the typed device table when
 * `typedLabJackDevices` is on.
 * @throws {NotFoundError} if the device does not exist.
 */
export const retrieveTarget = FLAGS.typedLabJackDevices
  ? retrieveTyped
  : retrieveGeneric;

/**
 * Writes the properties that changed from before to after, and keeps the channels that
 * another write stored since before. Writes the typed device table when
 * `typedLabJackDevices` is on. There, a port newly mapped takes its pin from a port of
 * another kind. On a T7, a newly mapped Mux80 port takes the Mux80 address lines DIO20
 * to DIO22 that the write does not newly map, and a newly mapped address line removes
 * the Mux80 ports and detaches the Mux80. A write to the same port map that lands
 * between the retrieve and the set is lost, as the set replaces the whole map.
 * @throws {ValidationError} if the write newly maps both a Mux80 port and a Mux80
 * address line on a T7.
 */
export const writeProperties = FLAGS.typedLabJackDevices ? writeTyped : writeGeneric;

const useGenericProperties = (key: device.Key): Properties | undefined =>
  useByKey(key)?.properties;

const useTypedProperties = (key: device.Key): Properties | undefined => {
  const dev = useRetrieve({ key }).data;
  return dev == null ? undefined : toProperties(dev);
};

/**
 * The channels of the device with the key as generic properties, or undefined until
 * they resolve or on failure. Reads the typed device table when `typedLabJackDevices`
 * is on.
 */
export const useProperties = FLAGS.typedLabJackDevices
  ? useTypedProperties
  : useGenericProperties;

const createGeneric = async (
  client: Synnax,
  channels: channel.New[],
  _: Properties,
): Promise<channel.Channel[]> => await client.channels.create(channels);

const portKeys = ({ AI, AO, DI, DO }: Properties): Set<channel.Key> =>
  new Set([
    ...Object.values(AI.channels),
    ...Object.values(DI.channels),
    ...[...Object.values(AO.channels), ...Object.values(DO.channels)].flatMap(
      ({ command, state }) => [command, state],
    ),
  ]);

// A port that loses its pin or its command on the typed table keeps its channels, so a
// later configure of the port takes them back by name.
const createTyped = async (
  client: Synnax,
  channels: channel.New[],
  properties: Properties,
): Promise<channel.Channel[]> => {
  const created = await client.channels.create(channels, {
    retrieveIfNameExists: true,
  });
  const taken = portKeys(properties);
  created.forEach((c, i) => {
    const { name, index = 0, dataType, isIndex = false } = channels[i];
    // An index channel is its own index.
    const fits =
      c.isIndex === isIndex &&
      (isIndex || c.index === index) &&
      c.dataType.equals(dataType);
    if (!fits)
      throw new Error(
        `Channel ${name} already exists with another data type or index. Rename it.`,
      );
    if (taken.has(c.key))
      throw new Error(`Channel ${name} already belongs to another port. Rename it.`);
  });
  return created;
};

/**
 * Creates the port channels of a task in order. On the typed table, when
 * `typedLabJackDevices` is on, a channel whose name exists with the same data type and
 * index is taken back, unless a port of properties holds it.
 * @throws {Error} if a name exists with another data type or index, or belongs to
 * another port, on the typed table.
 */
export const createChannels = FLAGS.typedLabJackDevices ? createTyped : createGeneric;
