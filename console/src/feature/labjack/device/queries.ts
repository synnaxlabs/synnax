// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { labjack, type Synnax, type task } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";

import { Device } from "@/platform/device";

const RESOURCE_NAME = "LabJack device";

export type RetrieveQuery = labjack.device.RetrieveSingleParams;

/** The LabJack devices, with their statuses. `useSuspended` waits for one to load. */
export const {
  use: useSuspended,
  useRetrieve,
  useMultiple,
  useRetrieveMultiple,
  useRename,
  useDelete,
} = Device.createQueries<
  labjack.device.Device,
  labjack.device.RetrieveRequest,
  labjack.device.Action
>({
  name: RESOURCE_NAME,
  pluralName: "LabJack devices",
  table: (client) => client.labjack.devices,
  set: labjack.device.set,
});

export interface SaveParams extends Pick<
  labjack.device.Device,
  "key" | "name" | "identifier"
> {}

/** Names a LabJack device and sets its identifier in one atomic write. */
export const { useUpdate: useSave } = Flux.createUpdate<SaveParams>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { key, name, identifier } = data;
    await client.labjack.devices.dispatch(key, [
      labjack.device.set({ path: ["name"], value: name }),
      labjack.device.set({ path: ["identifier"], value: identifier }),
    ]);
    return data;
  },
});

export interface ChangeIdentifierParams extends Pick<
  labjack.device.Device,
  "key" | "identifier"
> {}

export const { useUpdate: useChangeIdentifier } =
  Flux.createUpdate<ChangeIdentifierParams>({
    name: "LabJack device identifier",
    verbs: { present: "change", past: "changed", participle: "changing" },
    update: async ({ client, data }) => {
      const { key, identifier } = data;
      await client.labjack.devices.dispatch(
        key,
        labjack.device.set({ path: ["identifier"], value: identifier }),
      );
      return data;
    },
  });

export const useReplace = Device.createUseReplace({
  name: RESOURCE_NAME,
  replace: async (client, { key, replacement, ports }) =>
    await client.labjack.devices.replace(key, replacement, { ports }),
  affected: (_, key) => [labjack.device.resourceID(key)],
});

/** Returns what a replace of the device would change in its tasks. */
export const planReplace = async (
  client: Synnax,
  { key, replacement, ports }: Device.ReplaceParams,
): Promise<task.Refit> =>
  await client.labjack.devices.replace(key, replacement, { ports, dryRun: true });
