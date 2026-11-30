// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat, type Synnax, ValidationError } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";

import { Device } from "@/platform/device";

const RESOURCE_NAME = "EtherCAT slave";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = ethercat.slave.RetrieveSingleParams;

/** The EtherCAT slave with the key, with its status. */
export const { use: useSuspended, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  ethercat.slave.Slave
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.ethercat.slaves.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.ethercat.slaves.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.ethercat.slaves.watch(query).getCached(),
});

export interface RenameParams extends Pick<ethercat.slave.Slave, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.ethercat.slaves.dispatch(
      key,
      ethercat.slave.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

const prefixOf = (identifier?: string): string | null =>
  Device.channelPrefix({ properties: { identifier } });

/**
 * @throws {ValidationError} if another slave or device, legacy or typed, has an
 * identifier that gives the same channel names.
 */
const checkClash = async (
  client: Synnax,
  key: ethercat.slave.Key,
  identifier: string,
): Promise<void> => {
  const prefix = prefixOf(identifier);
  if (prefix == null) return;
  const [slaves, niDevices, labjackDevices, devices] = await Promise.all([
    client.ethercat.slaves.retrieve({}),
    client.ni.devices.retrieve({}),
    client.labjack.devices.retrieve({}),
    client.devices.retrieve({}),
  ]);
  const typed = [
    ...slaves.filter((s) => s.key !== key),
    ...niDevices,
    ...labjackDevices,
  ];
  const other =
    typed.find((d) => prefixOf(d.identifier) === prefix) ??
    devices.find((d) => Device.channelPrefix(d) === prefix);
  if (other != null)
    throw new ValidationError(
      `${other.name} has an identifier that gives the same channel names. Pick ` +
        "another identifier.",
    );
};

export interface SaveParams extends Pick<
  ethercat.slave.Slave,
  "key" | "name" | "identifier"
> {}

/** Names an EtherCAT slave and sets its identifier in one atomic write. */
export const { useUpdate: useSave } = Flux.createUpdate<SaveParams>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { key, name, identifier } = data;
    await checkClash(client, key, identifier);
    await client.ethercat.slaves.dispatch(key, [
      ethercat.slave.set({ path: ["name"], value: name }),
      ethercat.slave.set({ path: ["identifier"], value: identifier }),
    ]);
    return data;
  },
});

export interface ChangeIdentifierParams extends Pick<
  ethercat.slave.Slave,
  "key" | "identifier"
> {}

export const { useUpdate: useChangeIdentifier } =
  Flux.createUpdate<ChangeIdentifierParams>({
    name: "EtherCAT slave identifier",
    verbs: { present: "change", past: "changed", participle: "changing" },
    update: async ({ client, data }) => {
      const { key, identifier } = data;
      await checkClash(client, key, identifier);
      await client.ethercat.slaves.dispatch(
        key,
        ethercat.slave.set({ path: ["identifier"], value: identifier }),
      );
      return data;
    },
  });

export type DeleteParams = ethercat.slave.Key | ethercat.slave.Key[];

/** Deletes EtherCAT slaves. */
export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.ethercat.slaves.delete(data);
    return data;
  },
});
