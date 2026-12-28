// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax, task } from "@synnaxlabs/client";
import { deep, type record } from "@synnaxlabs/x";
import type { FC } from "react";
import * as z from "zod";

import type { DeviceModule, Holder } from "@/platform/bus/device";
import { Device } from "@/platform/device";
import { Task } from "@/platform/task";

/** The config of a task that runs on one device. */
interface Config extends record.Unknown {
  /** Absent for a typed device until the user picks one. */
  device?: string;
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

/** A device that a task form renders against. */
export interface FormDevice {
  key: string;
  name: string;
  configured: boolean;
}

interface CreateFormParams<D extends FormDevice, C extends ConfigZ> {
  device: DeviceModule<D>;
  schemas: ReturnType<typeof createSchemas<string, C>>;
  Content: FC<Device.TaskFormContentProps<D>>;
  /** Gives the task its channels, and keeps them in the channels of holder. */
  configure: (
    client: Synnax,
    config: z.infer<C>,
    holder: Holder,
    task: task.Key,
  ) => Promise<void>;
  /** Returns the inputs of a config, for a task that reads. */
  inputs?: Task.WrapFormParams<ReturnType<typeof createSchemas<string, C>>>["inputs"];
  /** Returns the tooltip of Redeploy. Runs under the form. */
  useRedeployTooltip: () => string | undefined;
}

/**
 * Returns the form of a task on one device. A deploy needs a device, and stores the
 * channels that configure keeps on it, so the next deploy reuses them.
 */
export const createForm = <D extends FormDevice, C extends ConfigZ>({
  device: { channels, use, resourceID, useConnectModal, useNoneSelected, Select },
  schemas,
  Content,
  configure,
  inputs,
  useRedeployTooltip,
}: CreateFormParams<D, C>) => {
  const Form = Device.wrapTaskForm({
    use,
    resourceID,
    useConfigure: useConnectModal,
    useNoneSelected,
    Content,
  });
  const onConfigure: Task.OnConfigure<C> = async (client, config, _, key) => {
    if (config.device == null) throw new Error("Device is required");
    const stored = await channels.retrieve(client, config.device);
    // The client can freeze its record, and configure writes new channels into holder.
    const holder = deep.copy(stored);
    try {
      await configure(client, config, holder, key);
    } finally {
      // A deploy that fails partway keeps the channels it made for the next one.
      await channels.store(client, holder, stored);
    }
    return [config, holder.rack];
  };
  return Task.wrapForm({
    Properties: Select,
    Form,
    schemas,
    deployConfigZ: schemas.config.extend({ device: Task.deviceKeyZ }),
    type: schemas.type.value,
    onConfigure,
    inputs,
    useRedeployTooltip,
  });
};
