// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device, icd, task } from "@synnaxlabs/client";
import { deep, type record } from "@synnaxlabs/x";
import type { FC } from "react";
import { z } from "zod";

import { Device } from "@/platform/device";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

/** The config of a task that reads the ICD entries of one device. */
export interface ReadConfig extends record.Unknown {
  device: device.Key;
  entries: icd.ReadEntry[];
}

/** Returns the schemas of a read task of type with config. */
export const createReadSchemas = <
  Type extends string,
  Config extends z.ZodType<ReadConfig>,
>(
  type: Type,
  config: Config,
) =>
  ({
    type: z.literal(type),
    config,
    statusData: z.unknown().optional(),
  }) as const satisfies task.Schemas;

export type ReadSchemas<Config extends z.ZodType<ReadConfig> = z.ZodType<ReadConfig>> =
  ReturnType<typeof createReadSchemas<string, Config>>;

/** The properties of a device that bus read tasks run on. */
export interface Properties extends record.Unknown {
  read: Task.StoredChannels["read"];
}

/** The device module of a make whose read tasks run on one device. */
export interface ReadDevice<
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
> {
  SCHEMAS: device.DeviceSchemas<P, Make, Model>;
  use: Device.WrapTaskFormParams<device.Device<P, Make, Model>>["use"];
  useConnectModal: Device.WrapTaskFormParams<
    device.Device<P, Make, Model>
  >["useConfigure"];
  useNoneSelected: () => Device.NoneSelectedParams;
  Select: FC;
}

export interface CreateReadParams<
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
  Config extends ReadConfigZ,
> {
  device: ReadDevice<P, Make, Model>;
  schemas: ReadSchemas<Config>;
}

/** The config schema of a read task that a form can edit. */
export type ReadConfigZ = z.ZodObject & z.ZodType<ReadConfig>;

/**
 * Returns the form of a read task. A deploy needs a device, gives each field that an
 * enabled entry reads a channel, and stores the channels on the device so the next
 * deploy reuses them.
 */
export const createRead = <
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
  Config extends ReadConfigZ,
>({
  device: { SCHEMAS, use, useConnectModal, useNoneSelected, Select },
  schemas,
}: CreateReadParams<P, Make, Model, Config>) => {
  const Form = Device.wrapTaskForm({
    use,
    useConfigure: useConnectModal,
    useNoneSelected,
    Content: ICD.Entries,
  });
  const onConfigure: Task.OnConfigure<Config> = async (client, config) => {
    const dev = await client.devices.retrieve({ key: config.device, schemas: SCHEMAS });
    // A deploy that fails partway keeps the channels it made for the next one.
    const before = deep.copy(dev.properties);
    try {
      await ICD.configureEntries(client, config.entries, dev, dev.properties.read);
    } finally {
      await Device.setProperties(client, dev, before, SCHEMAS);
    }
    return [config, dev.rack];
  };
  return Task.wrapForm({
    Properties: Select,
    Form,
    schemas,
    deployConfigZ: schemas.config.extend({ device: Task.deviceKeyZ }),
    type: schemas.type.value,
    onConfigure,
  });
};
