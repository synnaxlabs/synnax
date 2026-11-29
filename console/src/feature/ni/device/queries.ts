// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type device, ni } from "@synnaxlabs/client";
import { Device as PDevice, Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";

import { type Device, SCHEMAS } from "@/feature/ni/device/types";
import { Device as PlatformDevice } from "@/platform/device";

const { useResult } = PDevice.createRetrieve(SCHEMAS);

/** The device the form's config names, or undefined until it resolves or on failure. */
export const useFromConfig = PlatformDevice.createUseFromConfig(useResult);

const { useResult: useResultMultiple } = PDevice.createRetrieveMultiple(SCHEMAS);

/** The devices the keys name, or undefined until they resolve or on failure. */
export const useByKeys = (keys: device.Key[]): Device[] | undefined =>
  useResultMultiple(keys.length === 0 ? null : { where: { key: { in: keys } } }).data;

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

export interface SaveParams extends Pick<
  ni.device.Device,
  "key" | "name" | "identifier"
> {}

/** Names an NI device and sets its identifier. */
export const { useUpdate: useSave } = Flux.createUpdate<SaveParams>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { key, name, identifier } = data;
    await client.ni.devices.dispatch(key, [
      ni.device.set({ path: ["name"], value: name }),
      ni.device.set({ path: ["identifier"], value: identifier }),
    ]);
    return data;
  },
});

export interface ChangeIdentifierParams extends Pick<
  ni.device.Device,
  "key" | "identifier"
> {}

export const { useUpdate: useChangeIdentifier } =
  Flux.createUpdate<ChangeIdentifierParams>({
    name: "NI device identifier",
    verbs: { present: "change", past: "changed", participle: "changing" },
    update: async ({ client, data }) => {
      const { key, identifier } = data;
      await client.ni.devices.dispatch(
        key,
        ni.device.set({ path: ["identifier"], value: identifier }),
      );
      return data;
    },
  });

export type DeleteParams = ni.device.Key | ni.device.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.ni.devices.delete(data);
    return data;
  },
});
