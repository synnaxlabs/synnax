// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device, Synnax, task } from "@synnaxlabs/client";
import { deep, type record } from "@synnaxlabs/x";
import type { FC } from "react";
import { z } from "zod";

import type { DeviceModule, Properties } from "@/platform/bus/device";
import { Device } from "@/platform/device";
import { Task } from "@/platform/task";

/** The config of a task that runs on one device. */
interface Config extends record.Unknown {
  device: device.Key;
}

/** The config schema of a task on one device that a form can edit. */
export type ConfigZ<C extends Config = Config> = z.ZodObject & z.ZodType<C>;

/** Returns the schemas of a task of type with config. */
export const createSchemas = <Type extends string, C extends z.ZodType<Config>>(
  type: Type,
  config: C,
) =>
  ({
    type: z.literal(type),
    config,
    statusData: z.unknown().optional(),
  }) as const satisfies task.Schemas;

interface CreateFormParams<
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
  C extends ConfigZ,
> {
  device: DeviceModule<P, Make, Model>;
  schemas: ReturnType<typeof createSchemas<string, C>>;
  Content: FC<Device.TaskFormContentProps<device.Device<P, Make, Model>>>;
  /** Gives the task its channels, and keeps them in the properties of dev. */
  configure: (
    client: Synnax,
    config: z.infer<C>,
    dev: device.Device<P, Make, Model>,
    task: task.Key,
  ) => Promise<void>;
  /** Returns the tooltip of Redeploy. Runs under the form. */
  useRedeployTooltip: () => string | undefined;
}

/**
 * Returns the form of a task on one device. A deploy needs a device, and stores the
 * channels that configure keeps on it, so the next deploy reuses them.
 */
export const createForm = <
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
  C extends ConfigZ,
>({
  device: { SCHEMAS, use, useConnectModal, useNoneSelected, Select },
  schemas,
  Content,
  configure,
  useRedeployTooltip,
}: CreateFormParams<P, Make, Model, C>) => {
  const Form = Device.wrapTaskForm({
    use,
    useConfigure: useConnectModal,
    useNoneSelected,
    Content,
  });
  const onConfigure: Task.OnConfigure<C> = async (client, config, _, key) => {
    const dev = await client.devices.retrieve({ key: config.device, schemas: SCHEMAS });
    // A deploy that fails partway keeps the channels it made for the next one.
    const before = deep.copy(dev.properties);
    try {
      await configure(client, config, dev, key);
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
    useRedeployTooltip,
  });
};
