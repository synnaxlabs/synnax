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
import type { Device } from "@/platform/device";
import { ICD } from "@/platform/icd";

/** The config of a task that reads the ICD entries of one device. */
export interface ReadConfig extends record.Unknown {
  device: device.Key;
  entries: bus.ReadEntry[];
}

/** The schemas of a read task, as createSchemas returns them. */
export type ReadSchemas<Config extends z.ZodType<ReadConfig> = z.ZodType<ReadConfig>> =
  ReturnType<typeof createSchemas<string, Config>>;

const ENTRIES = deep.path<{ config: { entries: bus.ReadEntry[] } }>().config.entries;

const useRedeployTooltip = () => {
  const entries = PForm.useFieldValue(ENTRIES);
  return ICD.useRedeployTooltip(entries.map(({ icd }) => icd));
};

export interface CreateReadParams<
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
  Config extends ConfigZ<ReadConfig>,
> {
  device: DeviceModule<P, Make, Model>;
  schemas: ReadSchemas<Config>;
  /** Hides the poll of each entry, for a device that sends on its own. */
  pollUnsupported?: boolean;
}

/**
 * Returns the form of a read task. A deploy gives each field that an enabled entry
 * reads a channel.
 */
export const createRead = <
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
  Config extends ConfigZ<ReadConfig>,
>({
  device,
  schemas,
  pollUnsupported = false,
}: CreateReadParams<P, Make, Model, Config>) => {
  const Content = (
    props: Device.TaskFormContentProps<device.Device<P, Make, Model>>,
  ) => <ICD.Entries {...props} pollUnsupported={pollUnsupported} />;
  return createForm({
    device,
    schemas,
    Content,
    configure: async (client, { entries }, dev) =>
      await ICD.configureEntries(client, entries, dev, dev.properties.read),
    useRedeployTooltip,
  });
};
