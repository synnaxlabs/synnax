// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, type Synnax, type task } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";

import { suggestIdentifiers } from "@/feature/ni/device/identifier";
import { Device } from "@/platform/device";

const { useResult: useTypedResult } = Flux.createRetrieve<
  { keys: ni.device.Key[] },
  ni.device.Device[]
>({
  name: "NI devices",
  retrieve: async ({ client, query: { keys } }) =>
    await client.ni.devices.retrieve(keys),
  onChange: ({ client, query: { keys } }, handler) =>
    client.ni.devices.watch(keys).onChange(handler),
  getCached: ({ client, query: { keys } }) => client.ni.devices.watch(keys).getCached(),
});

/** The typed NI devices the keys name, or undefined until they resolve or fail. */
export const useTypedByKeys = (keys: ni.device.Key[]): ni.device.Device[] | undefined =>
  useTypedResult(keys.length === 0 ? null : { keys }).data;

const RESOURCE_NAME = "NI device";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = ni.device.RetrieveSingleParams;

/** The NI device with the key, with its status, from the typed device table. */
export const { use, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  ni.device.Device
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.ni.devices.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.ni.devices.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.ni.devices.watch(query).getCached(),
});

/** The NI devices that the request selects, with their statuses. */
export const { useResult: useRetrieveMultiple } = Flux.createRetrieve<
  ni.device.RetrieveRequest,
  ni.device.Device[]
>({
  name: "NI devices",
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) =>
    (await client.ni.devices.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.ni.devices.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) => client.ni.devices.watch(query).getCached()?.records,
});

export interface RenameParams extends Pick<ni.device.Device, "key" | "name"> {}

/**
 * Sets the name or identifier of an NI device. Each field is its own set action, so a
 * concurrent write to another field survives.
 */
const configure = async (
  client: Synnax,
  key: ni.device.Key,
  change: Partial<Pick<ni.device.Device, "name" | "identifier">>,
): Promise<void> =>
  await client.ni.devices.dispatch(
    key,
    Object.entries(change).map(([path, value]) =>
      ni.device.set({ path: [path], value }),
    ),
  );

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.ni.devices.rename(key, name);
    return data;
  },
});

export interface SaveParams extends Pick<ni.device.Device, "key" | "name"> {
  identifier: string;
}

/** Names an NI device and sets its identifier. */
export const { useUpdate: useSave } = Flux.createUpdate<SaveParams>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { key, name, identifier } = data;
    await configure(client, key, { name, identifier });
    return data;
  },
});

const prefixOf = (identifier?: string): string | null =>
  Device.channelPrefix({ properties: { identifier } });

/**
 * Gives each NI device with no identifier the first suggested identifier whose channel
 * names no other NI device, LabJack device, or EtherCAT slave uses.
 */
export const { useUpdate: useConfigureMany } = Flux.createUpdate<ni.device.Key[]>({
  name: "NI devices",
  verbs: verbs.UPDATE,
  update: async ({ client, data: keys }) => {
    for (const key of keys) {
      // A fresh read sees the identifiers that earlier keys saved.
      const [niDevices, labjackDevices, slaves] = await Promise.all([
        client.ni.devices.retrieve({}),
        client.labjack.devices.retrieve({}),
        client.ethercat.slaves.retrieve({}),
      ]);
      const dev = niDevices.find((d) => d.key === key);
      if (dev == null || dev.identifier != null) continue;
      const taken = new Set(
        [...niDevices.filter((d) => d.key !== key), ...labjackDevices, ...slaves]
          .map((d) => prefixOf(d.identifier))
          .filter((prefix) => prefix != null),
      );
      const identifier = Device.firstFreeIdentifier(
        suggestIdentifiers({ location: dev.alias, name: dev.name }),
        taken,
      );
      if (identifier == null)
        throw new Error(
          `Synnax cannot suggest a free identifier for ${dev.name}. Configure the ` +
            "device by hand.",
        );
      await configure(client, key, { identifier });
    }
    return keys;
  },
});

export interface ChangeIdentifierParams extends Pick<ni.device.Device, "key"> {
  identifier: string;
}

export const { useUpdate: useChangeIdentifier } =
  Flux.createUpdate<ChangeIdentifierParams>({
    name: "NI device identifier",
    verbs: { present: "change", past: "changed", participle: "changing" },
    update: async ({ client, data }) => {
      const { key, identifier } = data;
      await configure(client, key, { identifier });
      return data;
    },
  });

export const useReplace = Device.createUseReplace({
  name: RESOURCE_NAME,
  replace: async (client, { key, replacement, ports }) =>
    await client.ni.devices.replace(key, replacement, { ports }),
  affected: (_, key) => [ni.device.resourceID(key)],
});

/** Returns what a replace of the device would change in its tasks. */
export const planReplace = async (
  client: Synnax,
  { key, replacement, ports }: Device.ReplaceParams,
): Promise<task.Refit> =>
  await client.ni.devices.replace(key, replacement, { ports, dryRun: true });

export type DeleteParams = ni.device.Key | ni.device.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.ni.devices.delete(data);
    return data;
  },
});
