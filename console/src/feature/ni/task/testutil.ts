// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type device, ni, type Synnax } from "@synnaxlabs/client";
import type { Status } from "@synnaxlabs/lyra/status";
import { id, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import type { FC } from "react";

import { Device } from "@/feature/ni/device";
import {
  createTestDevice,
  type CreateTestDeviceOptions,
} from "@/platform/device/testutil";
import type { Task } from "@/platform/task";
import {
  awaitEditableForm,
  renderTaskFormTab,
  type RenderTaskFormTabOptions,
  type RenderTaskFormTabResult,
} from "@/platform/task/testutil";

type New = device.New<typeof Device.SCHEMAS.properties, typeof Device.SCHEMAS.make>;

export interface CreateNIDeviceOptions extends Partial<Omit<New, "properties">> {
  properties?: Partial<Device.Properties>;
}

/**
 * Creates a configured NI device on the live Core, on a new rack unless the options
 * name one. The device gets a unique identifier so channels created from it never
 * collide across runs.
 */
export const createNIDevice = async (
  client: Synnax,
  { properties, rack, ...overrides }: CreateNIDeviceOptions = {},
): Promise<Device.Device> => {
  const rackKey =
    rack ?? (await client.racks.create({ name: uniqueName("ni_rack") })).key;
  const dev = await client.devices.create(
    {
      key: uuid.create(),
      name: uniqueName("ni_dev"),
      rack: rackKey,
      location: "Dev1",
      make: Device.MAKE,
      model: "TEST-MODEL",
      configured: true,
      properties: { ...Device.ZERO_PROPERTIES, identifier: id.create(), ...properties },
      ...overrides,
    },
    Device.SCHEMAS,
  );
  // Task forms read the typed NI device, so one with the same key must exist.
  await client.ni.devices.create({
    key: dev.key,
    rack: dev.rack,
    name: dev.name,
    resourceName: id.create(),
    model: dev.model,
    alias: dev.location,
    identifier: dev.properties.identifier,
    hardware: dev.properties.hardware,
  });
  // Core metadata is eventually consistent; wait until the device is retrievable so
  // task configuration flows see it.
  await waitFor(async () => {
    await client.devices.retrieve({ key: dev.key, schemas: Device.SCHEMAS });
  });
  return dev;
};

/**
 * Creates an unconfigured legacy NI row and a typed NI device with the same UUID key.
 * No deployment holds both, since the NI cut deletes each legacy row. The specs need
 * the pair only while the generic device tree lists legacy rows and the NI configure
 * form reads the typed table.
 */
export const createFoundNIDevice = async (
  client: Synnax,
  { name }: Pick<CreateTestDeviceOptions, "name"> = {},
): Promise<device.Device> => {
  const dev = await createTestDevice(client, {
    key: uuid.create(),
    make: Device.MAKE,
    configured: false,
    name,
  });
  await client.ni.devices.create({
    key: dev.key,
    rack: dev.rack,
    name: dev.name,
    resourceName: id.create(),
    model: dev.model,
    alias: dev.location,
  });
  return dev;
};

/**
 * Creates a typed NI device with no legacy row, as the NI scan does. It is configured
 * unless the overrides clear its identifier.
 */
export const createTypedNIDevice = async (
  client: Synnax,
  rack: number,
  overrides: Partial<ni.device.New> = {},
): Promise<ni.device.Device> =>
  await client.ni.devices.create({
    rack,
    name: uniqueName("ni_dev"),
    resourceName: id.create(),
    model: "TEST-MODEL",
    alias: "Dev1",
    identifier: id.create(),
    hardware: createHardware(),
    ...overrides,
  });

/**
 * The ports of an X Series style device. ai0 to ai7 pair with ai8 to ai15, default to
 * differential, and also take thermocouples. It has two analog outputs, two 8-line
 * digital ports, four counters, the terminals PFI0 to PFI3, and analog ranges.
 */
export const createHardware = (): ni.device.Hardware =>
  ni.device.hardwareZ.parse({
    analogInputs: Array.from({ length: 16 }, (_, port) =>
      port < 8
        ? {
            port,
            terminalConfigs: ["RSE", "NRSE", "Diff"],
            defaultTerminalConfig: "Diff",
            types: ["ai_voltage", "ai_thermocouple"],
            negative: port + 8,
          }
        : {
            port,
            terminalConfigs: ["RSE", "NRSE"],
            defaultTerminalConfig: "RSE",
            types: ["ai_voltage"],
          },
    ),
    analogOutputs: [0, 1].map((port) => ({ port, types: ["ao_voltage"] })),
    counterInputs: [0, 1, 2, 3].map((port) => ({ port, types: ["ci_frequency"] })),
    digitalPorts: [
      { port: 0, lines: 8, input: true, output: true },
      { port: 1, lines: 8, input: true, output: true },
    ],
    terminals: ["PFI0", "PFI1", "PFI2", "PFI3"],
    aiMinRate: 1,
    aiVoltageRanges: [
      { lower: -1, upper: 1 },
      { lower: -10, upper: 10 },
    ],
    aiCurrentRanges: [{ lower: -0.02, upper: 0.02 }],
    aoVoltageRanges: [{ lower: -10, upper: 10 }],
    aoCurrentRanges: [{ lower: 0, upper: 0.02 }],
    aiMaxSingleChannelRate: 2_000_000,
    aiMaxMultiChannelRate: 1_000_000,
  });

export interface RenderNITaskFormResult extends RenderTaskFormTabResult {
  /** Live view of the status notifications raised while the form is mounted. */
  statuses: Status.NotificationSpec[];
}

/**
 * Renders a wrapped NI task form the way the task panel does (via renderTaskFormTab)
 * with a status capture mounted alongside it, so specs can assert on notifications
 * raised by the deploy flow. Resolves once the form is editable, so field queries
 * cannot land in the preview window.
 */
export const renderNITaskForm = async (
  Form: FC<Task.FormTabProps>,
  options: Omit<RenderTaskFormTabOptions, "onStatuses"> = {},
): Promise<RenderNITaskFormResult> => {
  const statuses: Status.NotificationSpec[] = [];
  const result = await renderTaskFormTab(Form, {
    ...options,
    onStatuses: (next: Status.NotificationSpec[]) => {
      statuses.length = 0;
      statuses.push(...next);
    },
  });
  await awaitEditableForm();
  return { ...result, statuses };
};
