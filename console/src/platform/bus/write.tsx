// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { bus, icd } from "@synnaxlabs/client";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep, type record } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import type { z } from "zod";

import type { DeviceModule } from "@/platform/bus/device";
import {
  type ConfigZ,
  createForm,
  type createSchemas,
  type FormDevice,
} from "@/platform/bus/form";
import type { Device } from "@/platform/device";
import { ICD } from "@/platform/icd";

/** The config of a task that sends ICD messages to one device. */
export interface WriteConfig extends record.Unknown {
  /** The device of the task. A typed device can be absent until the user picks one. */
  device?: string;
  targets: bus.WriteTarget[];
}

/** The schemas of a write task, as createSchemas returns them. */
export type WriteSchemas<
  Config extends z.ZodType<WriteConfig> = z.ZodType<WriteConfig>,
> = ReturnType<typeof createSchemas<string, Config>>;

const TARGETS = deep.path<{ config: { targets: bus.WriteTarget[] } }>().config.targets;

export interface CreateWriteParams<
  D extends FormDevice,
  Config extends ConfigZ<WriteConfig>,
> {
  device: DeviceModule<D>;
  schemas: WriteSchemas<Config>;
  /** The type of identifier that each message needs, such as a CAN ID. */
  identifier?: icd.IdentifierType;
}

/**
 * Returns the form of a write task. A deploy gives each field that an enabled target
 * binds to a channel a command channel.
 */
export const createWrite = <D extends FormDevice, Config extends ConfigZ<WriteConfig>>({
  device,
  schemas,
  identifier,
}: CreateWriteParams<D, Config>) => {
  const Content = ({ device: dev }: Device.TaskFormContentProps<D>): ReactElement => (
    <ICD.RequireIdentifier type={identifier}>
      <ICD.Targets
        device={{ key: dev.key, name: dev.name, write: device.channels.of(dev).write }}
      />
    </ICD.RequireIdentifier>
  );
  const { useRedeployDevice } = device;
  const useRedeployTooltip = () => {
    const targets = PForm.useFieldValue(TARGETS);
    const redeployDevice = useRedeployDevice();
    return ICD.useRedeployTooltip(
      targets.map(({ icd }) => icd),
      redeployDevice,
    );
  };
  return createForm({
    device,
    schemas,
    Content,
    configure: async (client, { targets }, dev, task) =>
      await ICD.configureTargets(client, targets, dev, dev.write, {
        type: schemas.type.value,
        task,
      }),
    useRedeployTooltip,
  });
};
