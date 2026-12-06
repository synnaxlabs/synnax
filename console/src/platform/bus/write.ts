// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { bus, device } from "@synnaxlabs/client";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep, type record } from "@synnaxlabs/x";
import type { z } from "zod";

import type { DeviceModule, Properties } from "@/platform/bus/device";
import { type ConfigZ, createForm, type createSchemas } from "@/platform/bus/form";
import { ICD } from "@/platform/icd";

/** The config of a task that sends ICD messages to one device. */
export interface WriteConfig extends record.Unknown {
  device: device.Key;
  targets: bus.WriteTarget[];
}

/** The schemas of a write task, as createSchemas returns them. */
export type WriteSchemas<
  Config extends z.ZodType<WriteConfig> = z.ZodType<WriteConfig>,
> = ReturnType<typeof createSchemas<string, Config>>;

const TARGETS = deep.path<{ config: { targets: bus.WriteTarget[] } }>().config.targets;

const useRedeployTooltip = () => {
  const targets = PForm.useFieldValue(TARGETS);
  return ICD.useRedeployTooltip(targets.map(({ icd }) => icd));
};

export interface CreateWriteParams<
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
  Config extends ConfigZ<WriteConfig>,
> {
  device: DeviceModule<P, Make, Model>;
  schemas: WriteSchemas<Config>;
}

/**
 * Returns the form of a write task. A deploy gives each field that an enabled target
 * binds to a channel a command channel.
 */
export const createWrite = <
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
  Config extends ConfigZ<WriteConfig>,
>({
  device,
  schemas,
}: CreateWriteParams<P, Make, Model, Config>) =>
  createForm({
    device,
    schemas,
    Content: ICD.Targets,
    configure: async (client, { targets }, dev, task) =>
      await ICD.configureTargets(client, targets, dev, dev.properties.write, {
        type: schemas.type.value,
        task,
      }),
    useRedeployTooltip,
  });
