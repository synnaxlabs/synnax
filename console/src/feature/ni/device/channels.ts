// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, ni, type Synnax } from "@synnaxlabs/client";
import { deep, patch, primitive } from "@synnaxlabs/x";

import { useTypedByKeys } from "@/feature/ni/device/queries";
import { fromTyped, type View } from "@/feature/ni/device/view";
import type { Device as PlatformDevice } from "@/platform/device";

/** The key the channel of the built-in temperature sensor is stored under. */
export const BUILTIN_TEMP_KEY = "boardTempSensor";

/**
 * The channels that the read tasks of one kind keep on a device: a channel per port or
 * line. Zero is no channel.
 */
export interface ReadChannels {
  channels: Record<string, channel.Key>;
}

/**
 * The channels that the write tasks of one kind keep on a device: a command and a state
 * channel per port or line. Zero is no channel.
 */
export interface WriteChannels {
  channels: Record<string, PlatformDevice.CommandStatePair>;
}

interface ChannelsByKind {
  analogInput: ReadChannels;
  counterInput: ReadChannels;
  digitalInput: ReadChannels;
  analogOutput: WriteChannels;
  digitalOutput: WriteChannels;
}

/**
 * A kind of port whose channels a task stores on a device. Channels are keyed by port
 * number, by {@link BUILTIN_TEMP_KEY}, or by `${port}l${line}` for a digital line.
 */
export type ChannelKind = keyof ChannelsByKind;

/** A device that a task configures, with its channels of one kind. */
export interface Target<K extends ChannelKind> extends View {
  configured: boolean;
  channels: ChannelsByKind[K];
}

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

const mergeRead = (s: ReadChannels, b: ReadChannels, a: ReadChannels) => ({
  channels: mergeMap(s.channels, b.channels, a.channels),
});

const mergeWrite = (s: WriteChannels, b: WriteChannels, a: WriteChannels) => ({
  channels: mergeMap(s.channels, b.channels, a.channels),
});

const MERGE: {
  [K in ChannelKind]: (
    stored: ChannelsByKind[K],
    before: ChannelsByKind[K],
    after: ChannelsByKind[K],
  ) => ChannelsByKind[K];
} = {
  analogInput: mergeRead,
  counterInput: mergeRead,
  digitalInput: mergeRead,
  analogOutput: mergeWrite,
  digitalOutput: mergeWrite,
};

const orZero = (key?: channel.Key): channel.Key => key ?? 0;

const orAbsent = (key: channel.Key): channel.Key | undefined =>
  primitive.isZero(key) ? undefined : key;

const lineKey = (port: string, line: string): string => `${port}l${line}`;

const parseLineKey = (key: string): [number, number] => {
  const [port, line] = key.split("l").map(Number);
  return [port, line];
};

interface Pair {
  command?: channel.Key;
  state?: channel.Key;
}

const toPair = ({ command, state }: Pair) => ({
  command: orZero(command),
  state: orZero(state),
});

const fromPair = ({ command, state }: PlatformDevice.CommandStatePair) => ({
  command: orAbsent(command),
  state: orAbsent(state),
});

const TYPED_CHANNELS: {
  [K in ChannelKind]: (d: ni.device.Device) => ChannelsByKind[K];
} = {
  analogInput: ({ analogInput: { temperature, channels } }) => ({
    channels: {
      ...channels,
      ...(temperature == null ? {} : { [BUILTIN_TEMP_KEY]: temperature }),
    },
  }),
  counterInput: ({ counterInput }) => ({
    channels: Object.fromEntries(
      Object.entries(counterInput).flatMap(([p, c]) =>
        c.channel == null ? [] : [[p, c.channel]],
      ),
    ),
  }),
  digitalInput: ({ digitalInput }) => ({
    channels: Object.fromEntries(
      Object.entries(digitalInput).flatMap(([p, { lines }]) =>
        Object.entries(lines).map(([l, c]) => [lineKey(p, l), c]),
      ),
    ),
  }),
  analogOutput: ({ analogOutput }) => ({
    channels: Object.fromEntries(
      Object.entries(analogOutput).map(([p, pair]) => [p, toPair(pair)]),
    ),
  }),
  digitalOutput: ({ digitalOutput }) => ({
    channels: Object.fromEntries(
      Object.entries(digitalOutput).flatMap(([p, { lines }]) =>
        Object.entries(lines).map(([l, pair]) => [lineKey(p, l), toPair(pair)]),
      ),
    ),
  }),
};

const byPort = <V>(channels: Record<string, V>): Map<number, Record<number, V>> => {
  const ports = new Map<number, Record<number, V>>();
  Object.entries(channels).forEach(([key, value]) => {
    const [port, line] = parseLineKey(key);
    ports.set(port, { ...ports.get(port), [line]: value });
  });
  return ports;
};

const TO_TYPED: {
  [K in ChannelKind]: (c: ChannelsByKind[K]) => Partial<ni.device.Configuration>;
} = {
  analogInput: ({ channels: { [BUILTIN_TEMP_KEY]: temperature, ...ports } }) => ({
    analogInput: {
      temperature: temperature == null ? undefined : orAbsent(temperature),
      channels: Object.fromEntries(
        Object.entries(ports).map(([p, c]) => [Number(p), c]),
      ),
    },
  }),
  counterInput: ({ channels }) => ({
    counterInput: Object.fromEntries(
      Object.entries(channels).map(([p, c]) => [Number(p), { channel: orAbsent(c) }]),
    ),
  }),
  digitalInput: ({ channels }) => ({
    digitalInput: Object.fromEntries(
      [...byPort(channels)].map(([p, lines]) => [p, { lines }]),
    ),
  }),
  analogOutput: ({ channels }) => ({
    analogOutput: Object.fromEntries(
      Object.entries(channels).map(([p, pair]) => [Number(p), fromPair(pair)]),
    ),
  }),
  digitalOutput: ({ channels }) => ({
    digitalOutput: Object.fromEntries(
      [...byPort(channels)].map(([p, lines]) => [
        p,
        {
          lines: Object.fromEntries(
            Object.entries(lines).flatMap(([l, { command, state }]) =>
              command === 0 ? [] : [[l, { command, state: orAbsent(state) }]],
            ),
          ),
        },
      ]),
    ),
  }),
};

/** @returns whether c holds a channel that sits on an index: data or state. */
const holdsData = ({ channels }: ReadChannels | WriteChannels): boolean =>
  Object.values(channels).some((c) =>
    primitive.isNonZero(typeof c === "object" ? c.state : c),
  );

const typedTarget = <K extends ChannelKind>(
  d: ni.device.Device,
  kind: K,
): Target<K> => ({
  ...fromTyped(d),
  configured: d.identifier != null,
  channels: TYPED_CHANNELS[kind](d),
});

/** Retrieves the devices that a task configures, with their channels of the kind. */
export const retrieveTargets = async <K extends ChannelKind>(
  client: Synnax,
  keys: ni.device.Key[],
  kind: K,
): Promise<Target<K>[]> =>
  (await client.ni.devices.retrieve(keys)).map((d) => typedTarget(d, kind));

/**
 * Applies the changes from before to after to the channels of the kind on the device,
 * and keeps the keys that another write stored since before. A write of the same kind
 * that lands between the retrieve and the set is lost, as the set replaces the whole
 * kind.
 *
 * @param created - The index that the caller created for the kind, or 0. It is deleted
 * when the kind holds no data or state channel after the write, so that a retry can
 * take its name.
 */
export const writeChannels = async <K extends ChannelKind>(
  client: Synnax,
  key: ni.device.Key,
  kind: K,
  before: ChannelsByKind[K],
  after: ChannelsByKind[K],
  created: channel.Key = 0,
): Promise<void> => {
  const stored = await client.ni.devices.retrieve({ key });
  const merged = MERGE[kind](TYPED_CHANNELS[kind](stored), before, after);
  const written = { ...stored, ...TO_TYPED[kind](merged) };
  // The Core sets a map with number keys only as a whole, so one set writes the kind.
  await client.ni.devices.dispatch(
    key,
    patch.camelToSnake(
      { type: "set", set: { path: [kind], value: written[kind], guards: [] } },
      { schema: ni.device.deviceZ, data: stored },
    ),
  );
  if (primitive.isNonZero(created) && !holdsData(TYPED_CHANNELS[kind](written)))
    await client.channels.delete(created);
};

/**
 * The devices the keys name, with their channels of the kind, or undefined until they
 * resolve or on failure.
 */
export const useTargets = <K extends ChannelKind>(
  keys: ni.device.Key[],
  kind: K,
): Target<K>[] | undefined => useTypedByKeys(keys)?.map((d) => typedTarget(d, kind));
