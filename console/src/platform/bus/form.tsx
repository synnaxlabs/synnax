// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { task } from "@synnaxlabs/client";
import type { record } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";
import * as z from "zod";

import type { DeviceModule } from "@/platform/bus/device";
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
  /** Returns the tooltip of Redeploy. Runs under the form. */
  useRedeployTooltip: () => string | undefined;
}

/** Returns the form of a task on one device, which a deploy needs. */
export const createForm = <D extends FormDevice, C extends ConfigZ>({
  device: { use, resourceID, useConnectModal, useNoneSelected, Select },
  schemas,
  Content,
  useRedeployTooltip,
}: CreateFormParams<D, C>) => {
  const Form = Device.wrapTaskForm({
    use,
    resourceID,
    useConfigure: useConnectModal,
    useNoneSelected,
    Content,
  });
  const Properties = (): ReactElement => (
    <>
      <Select />
      <Task.FolderField />
    </>
  );
  return Task.wrapForm({
    Properties,
    Form,
    schemas,
    deployConfigZ: schemas.config.extend({ device: Task.deviceKeyZ }),
    type: schemas.type.value,
    useRedeployTooltip,
  });
};
