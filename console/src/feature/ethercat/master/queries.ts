// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";

const RESOURCE_NAME = "EtherCAT master";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = ethercat.master.RetrieveSingleParams;

/** The EtherCAT master with the key, with its status. */
export const { use: useSuspended, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  ethercat.master.Master
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.ethercat.masters.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.ethercat.masters.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.ethercat.masters.watch(query).getCached(),
});

/** The EtherCAT masters that the request selects. */
export const { useResult: useRetrieveMultiple } = Flux.createRetrieve<
  ethercat.master.RetrieveRequest,
  ethercat.master.Master[]
>({
  name: "EtherCAT masters",
  retrieve: async ({ client, query }) =>
    (await client.ethercat.masters.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.ethercat.masters.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) =>
    client.ethercat.masters.watch(query).getCached()?.records,
});

export interface RenameParams extends Pick<ethercat.master.Master, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.ethercat.masters.dispatch(
      key,
      ethercat.master.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

export type DeleteParams = ethercat.master.Key | ethercat.master.Key[];

/** Deletes EtherCAT masters and the slaves on their buses. */
export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.ethercat.masters.delete(data);
    return data;
  },
});
