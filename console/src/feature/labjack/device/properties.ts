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
  labjack,
  NotFoundError,
  type project,
  type rack,
  type Synnax,
} from "@synnaxlabs/client";
import { deep, patch, primitive } from "@synnaxlabs/x";

import { useRetrieve } from "@/feature/labjack/device/queries";
import {
  isMux80Port,
  type Model,
  MODELS,
  MUX80_ADDRESS_LINES,
  type Properties,
} from "@/feature/labjack/device/types";
import type { Device as PlatformDevice } from "@/platform/device";
import type { Task } from "@/platform/task";

/** A LabJack device that a task configures, with its channels as generic properties. */
export interface Target {
  key: labjack.device.Key;
  name: string;
  rack: rack.Key;
  model: Model;
  configured: boolean;
  properties: Properties;
}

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

const toProperties = ({ identifier, ports }: labjack.device.Device): Properties => ({
  identifier,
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

const mapsMux80Port = (analogInput: Record<string, channel.Key>): boolean =>
  Object.keys(analogInput).some(isMux80Port);

const mapsAddressLine = ({ DI, DO }: Properties): boolean =>
  MUX80_ADDRESS_LINES.some((line) => line in DI.channels || line in DO.channels);

const toTyped = (
  stored: labjack.device.Device,
  properties: Properties,
): labjack.device.Device => {
  const { AI, AO, DI, DO } = properties;
  return {
    ...stored,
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
 * after does not newly map, and a newly mapped address line takes the pins of the Mux80
 * ports, so the Core refuses only a write that newly maps both.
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

/**
 * Retrieves the device that a task configures.
 * @throws {NotFoundError} if the key is absent or the device does not exist.
 */
export const retrieveTarget = async (
  client: Synnax,
  key: labjack.device.Key | undefined,
): Promise<Target> => {
  if (key == null) throw new NotFoundError("The task has no LabJack device");
  const dev = await client.labjack.devices.retrieve({ key });
  const { name, rack, model, identifier } = dev;
  return {
    key,
    name,
    rack,
    model: MODELS[model],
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

const merge = (s: Properties, b: Properties, a: Properties): Properties => ({
  ...a,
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

/**
 * Writes the properties that changed from before to after, and keeps the channels that
 * another write stored since before. A port newly mapped takes its pin from a port of
 * another kind. On a T7, a newly mapped Mux80 port takes the Mux80 address lines DIO20
 * to DIO22 that the write does not newly map, and a newly mapped address line removes
 * the Mux80 ports and detaches the Mux80. A write to the same port map that lands
 * between the retrieve and the set is lost, as the set replaces the whole map.
 * @throws {ValidationError} if the write newly maps both a Mux80 port and a Mux80
 * address line on a T7.
 */
export const writeProperties = async (
  client: Synnax,
  key: labjack.device.Key,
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
 * The channels of the device with the key as generic properties, or undefined until
 * they resolve or on failure.
 */
export const useProperties = (key: labjack.device.Key): Properties | undefined => {
  const dev = useRetrieve({ key }).data;
  return dev == null ? undefined : toProperties(dev);
};

const portKeys = ({ AI, AO, DI, DO }: Properties): Set<channel.Key> =>
  new Set([
    ...Object.values(AI.channels),
    ...Object.values(DI.channels),
    ...[...Object.values(AO.channels), ...Object.values(DO.channels)].flatMap(
      ({ command, state }) => [command, state],
    ),
  ]);

/** A channel that a task needs for a port. */
export interface NewPortChannel {
  /** The name that the user gave the channel. Empty for defaultName. */
  name: string;
  /** The name that holds the identifier of the device and the port. */
  defaultName: string;
  dataType: string;
}

/**
 * Creates the port channels of a task in order. A port that loses its pin or its
 * command keeps its channels, so a later configure of the port takes back the one with
 * its default name, unless a port of properties or of another device holds it: two
 * devices can have one identifier. The Core refuses a name that the user gave when a
 * channel has it.
 * @param create - Creates the channels that do not exist, once every check passes.
 * @param openProject - The open project, in which each default name is read.
 * @throws {Error} if a default name exists with another data type, or belongs to
 * another port or device.
 */
export const createChannels = async (
  client: Synnax,
  create: Task.CreateChannels,
  channels: NewPortChannel[],
  properties: Properties,
  openProject?: project.Key,
): Promise<channel.Channel[]> => {
  const isNamed = ({ name }: NewPortChannel): boolean => primitive.isNonZero(name);
  const defaults = channels.filter((c) => !isNamed(c));
  const names = defaults.map(({ defaultName }) => defaultName.normalize());
  const found =
    names.length === 0
      ? []
      : await client.channels.retrieve({
          where: { path: { in: names } },
          project: openProject,
        });
  const existing = new Map(found.map((c) => [c.name, c]));
  const taken = portKeys(properties);
  const devices = found.length === 0 ? [] : await client.labjack.devices.retrieve({});
  const holders = devices.map((dev) => ({
    name: dev.name,
    keys: portKeys(toProperties(dev)),
  }));
  defaults.forEach(({ defaultName: name, dataType }) => {
    const c = existing.get(name.normalize());
    if (c == null) return;
    if (c.virtual || !c.dataType.equals(dataType))
      throw new Error(
        `Channel ${name} already exists with another data type. Rename it.`,
      );
    if (taken.has(c.key))
      throw new Error(
        `Channel ${name} already belongs to another port. Give this port another ` +
          "channel name.",
      );
    const holder = holders.find(({ keys }) => keys.has(c.key));
    if (holder != null)
      throw new Error(
        `Channel ${name} already belongs to the device ${holder.name}. Give this ` +
          "port another channel name, or change the identifier of one device.",
      );
  });
  const keptOf = (c: NewPortChannel): channel.Channel | undefined =>
    isNamed(c) ? undefined : existing.get(c.defaultName.normalize());
  const created = await create(
    channels
      .filter((c) => keptOf(c) == null)
      .map((c) => ({
        name: isNamed(c) ? c.name : c.defaultName,
        dataType: c.dataType,
      })),
  );
  return channels.map((c) => {
    const ch = keptOf(c) ?? created.shift();
    if (ch == null) throw new Error("the Core returned fewer channels than it created");
    return ch;
  });
};
