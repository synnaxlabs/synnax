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
import { patch, primitive } from "@synnaxlabs/x";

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
}: labjack.device.CommandStatePair): PlatformDevice.CommandStatePair => ({
  command,
  state: state ?? 0,
});

const fromPair = ({
  command,
  state,
}: PlatformDevice.CommandStatePair): labjack.device.CommandStatePair => ({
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

const toTyped = (
  stored: labjack.device.Device,
  { readIndex, writeStateIndex, AI, AO, DI, DO }: Properties,
): labjack.device.Device => ({
  ...stored,
  readIndex: orAbsent(readIndex),
  writeStateIndex: orAbsent(writeStateIndex),
  ports: labjack.device.portsZ.parse({
    ...stored.ports,
    analogInput: AI.channels,
    analogOutput: mapValues(AO.channels, fromPair),
    digitalInput: DI.channels,
    digitalOutput: mapValues(DO.channels, fromPair),
  }),
});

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

const writeTyped = async (
  client: Synnax,
  key: device.Key,
  before: Properties,
  after: Properties,
): Promise<void> => {
  const stored = await client.labjack.devices.retrieve({ key });
  const base = toTyped(stored, before);
  const actions = patch.diff(labjack.device.deviceZ, base, toTyped(stored, after));
  if (actions.length === 0) return;
  await client.labjack.devices.dispatch(
    key,
    actions.map((a) =>
      patch.camelToSnake(a, { schema: labjack.device.deviceZ, data: base }),
    ),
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
 * Writes the properties that changed from before to after, so a concurrent write to
 * other channels survives. Writes the typed device table when `typedLabJackDevices` is
 * on.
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
