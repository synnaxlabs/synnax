// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { labjack, Synnax } from "@synnaxlabs/client";
import { id } from "@synnaxlabs/x";

import { Device } from "@/feature/labjack/device";
import { Task } from "@/feature/labjack/task";

type AnalogReadChannel = Extract<Task.ReadChannel, { type: "analog" }>;
type DigitalReadChannel = Extract<Task.ReadChannel, { type: "digital" }>;
type ThermocoupleReadChannel = Extract<Task.ReadChannel, { type: "thermocouple" }>;
type AnalogWriteChannel = Extract<Task.WriteChannel, { type: "analog" }>;
type DigitalWriteChannel = Extract<Task.WriteChannel, { type: "digital" }>;

/** Builds a Core-safe device identifier (2-12 chars, letter first). */
const createIdentifier = (): string =>
  `l${id.create().replace(/[^a-zA-Z0-9]/g, "")}`.slice(0, 12);

export interface CreateLabJackDeviceOptions {
  model?: Device.Model;
  configured?: boolean;
  properties?: Partial<Device.Properties>;
}

const TYPED_MODELS: Record<Device.Model, labjack.device.Model> = {
  [Device.T4_MODEL]: "t4",
  [Device.T7_MODEL]: "t7",
  [Device.T8_MODEL]: "t8",
};

/**
 * Creates a rack and a LabJack device on the live Core with a unique identifier so
 * channels created from it never collide across runs. The device is in the typed table,
 * which task forms read, and in the generic table under the same key, which holds the
 * channels that task forms map ports to.
 */
export const createLabJackDevice = async (
  client: Synnax,
  {
    model = Device.T4_MODEL,
    configured = true,
    properties = {},
  }: CreateLabJackDeviceOptions = {},
): Promise<Device.Device> => {
  const rack = await client.racks.create({ name: `lj_rack_${id.create()}` });
  const props = {
    ...Device.ZERO_PROPERTIES,
    identifier: createIdentifier(),
    ...properties,
  };
  const typedModel = TYPED_MODELS[model];
  const typed = await client.labjack.devices.create({
    rack: rack.key,
    name: `lj_dev_${id.create()}`,
    serial: Math.floor(Math.random() * 400_000) * 10_000 + 7,
    connection: "LJM_ctUSB",
    model: typedModel,
    ports: { model: typedModel },
    identifier: configured ? props.identifier : "",
  });
  return await client.devices.create(
    {
      key: typed.key,
      name: typed.name,
      rack: rack.key,
      location: "dev1",
      make: Device.MAKE,
      model,
      configured,
      properties: props,
    },
    Device.SCHEMAS,
  );
};

export interface CreateTypedLabJackDeviceOptions {
  model?: "t4" | "t7";
  identifier?: string;
}

/**
 * Creates a rack and a typed LabJack device on the live Core, with a unique identifier
 * unless one is given. Task configs still reference the generic device table, so a
 * generic device holds the same key, as a migrated device does.
 */
export const createTypedLabJackDevice = async (
  client: Synnax,
  {
    model = "t7",
    identifier = createIdentifier(),
  }: CreateTypedLabJackDeviceOptions = {},
): Promise<string> => {
  const rack = await client.racks.create({ name: `lj_rack_${id.create()}` });
  const name = `lj_dev_${id.create()}`;
  const { key } = await client.labjack.devices.create({
    rack: rack.key,
    name,
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model,
    identifier,
    ports: { model },
  });
  await client.devices.create(
    {
      key,
      name,
      rack: rack.key,
      location: "dev1",
      make: Device.MAKE,
      model: model === "t7" ? Device.T7_MODEL : Device.T4_MODEL,
      configured: true,
      properties: { ...Device.ZERO_PROPERTIES, identifier },
    },
    Device.SCHEMAS,
  );
  return key;
};

/** Builds an analog read channel on the given port. */
export const createAnalogReadChannel = (
  port: string,
  overrides: Partial<AnalogReadChannel> = {},
): AnalogReadChannel => ({
  ...Task.createReadChannel("analog"),
  key: id.create(),
  port,
  ...overrides,
});

/** Builds a digital read channel on the given port. */
export const createDigitalReadChannel = (
  port: string,
  overrides: Partial<DigitalReadChannel> = {},
): DigitalReadChannel => ({
  ...Task.createReadChannel("digital"),
  key: id.create(),
  port,
  ...overrides,
});

/** Builds a thermocouple read channel on the given port. */
export const createThermocoupleReadChannel = (
  port: string,
  overrides: Partial<ThermocoupleReadChannel> = {},
): ThermocoupleReadChannel => ({
  ...Task.createReadChannel("thermocouple"),
  key: id.create(),
  port,
  ...overrides,
});

/** Builds an analog write channel on the given port. */
export const createAnalogWriteChannel = (
  port: string,
  overrides: Partial<AnalogWriteChannel> = {},
): AnalogWriteChannel => ({
  ...Task.createWriteChannel("analog"),
  key: id.create(),
  port,
  ...overrides,
  type: "analog",
});

/** Builds a digital write channel on the given port. */
export const createDigitalWriteChannel = (
  port: string,
  overrides: Partial<DigitalWriteChannel> = {},
): DigitalWriteChannel => ({
  ...Task.createWriteChannel("digital"),
  key: id.create(),
  port,
  ...overrides,
  type: "digital",
});
