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

/** The config of a task that reads the ICD entries of one device. */
export interface ReadConfig extends record.Unknown {
  /** The device of the task. A typed device can be absent until the user picks one. */
  device?: string;
  entries: bus.ReadEntry[];
}

/** The schemas of a read task, as createSchemas returns them. */
export type ReadSchemas<Config extends z.ZodType<ReadConfig> = z.ZodType<ReadConfig>> =
  ReturnType<typeof createSchemas<string, Config>>;

const ENTRIES = deep.path<{ config: { entries: bus.ReadEntry[] } }>().config.entries;

export interface CreateReadParams<
  D extends FormDevice,
  Config extends ConfigZ<ReadConfig>,
> {
  device: DeviceModule<D>;
  schemas: ReadSchemas<Config>;
  /**
   * Hides the start request and the poll of each entry, for a device that sends on its
   * own.
   */
  requestsUnsupported?: boolean;
  /** The type of identifier that each message needs, such as a CAN ID. */
  identifier?: icd.IdentifierType;
}

/**
 * Returns the form of a read task. A deploy gives each field that an enabled entry
 * reads a channel.
 */
export const createRead = <D extends FormDevice, Config extends ConfigZ<ReadConfig>>({
  device,
  schemas,
  requestsUnsupported = false,
  identifier,
}: CreateReadParams<D, Config>) => {
  const Content = ({ device: dev }: Device.TaskFormContentProps<D>): ReactElement => (
    <ICD.RequireIdentifier type={identifier}>
      <ICD.Entries
        device={{ name: dev.name, read: device.channels.of(dev).read }}
        requestsUnsupported={requestsUnsupported}
      />
    </ICD.RequireIdentifier>
  );
  const { useRedeployDevice } = device;
  const useRedeployTooltip = () => {
    const entries = PForm.useFieldValue(ENTRIES);
    const redeployDevice = useRedeployDevice();
    return ICD.useRedeployTooltip(
      entries.map(({ icd }) => icd),
      redeployDevice,
    );
  };
  return createForm({
    device,
    schemas,
    Content,
    configure: async (client, { entries }, dev) =>
      await ICD.configureEntries(client, entries, dev, dev.read),
    useRedeployTooltip,
  });
};
