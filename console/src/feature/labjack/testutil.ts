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
 * channels created from it never collide across runs, and stores the given properties
 * on it.
 */
export const createLabJackDevice = async (
  client: Synnax,
  {
    model = Device.T4_MODEL,
    configured = true,
    properties = {},
  }: CreateLabJackDeviceOptions = {},
): Promise<Device.Target> => {
  const rack = await client.racks.create({ name: `lj_rack_${id.create()}` });
  const typedModel = TYPED_MODELS[model];
  const { key } = await client.labjack.devices.create({
    rack: rack.key,
    name: `lj_dev_${id.create()}`,
    serial: Math.floor(Math.random() * 400_000) * 10_000 + 7,
    connection: "LJM_ctUSB",
    model: typedModel,
    ports: { model: typedModel },
    identifier: configured ? createIdentifier() : "",
  });
  const { properties: before } = await Device.retrieveTarget(client, key);
  await Device.writeProperties(client, key, before, { ...before, ...properties });
  return await Device.retrieveTarget(client, key);
};

export interface CreateTypedLabJackDeviceOptions {
  model?: "t4" | "t7";
  identifier?: string;
}

/**
 * Creates a rack and a LabJack device on the live Core, with a unique identifier unless
 * one is given.
 */
export const createTypedLabJackDevice = async (
  client: Synnax,
  {
    model = "t7",
    identifier = createIdentifier(),
  }: CreateTypedLabJackDeviceOptions = {},
): Promise<string> => {
  const rack = await client.racks.create({ name: `lj_rack_${id.create()}` });
  const { key } = await client.labjack.devices.create({
    rack: rack.key,
    name: `lj_dev_${id.create()}`,
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model,
    identifier,
    ports: { model },
  });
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
