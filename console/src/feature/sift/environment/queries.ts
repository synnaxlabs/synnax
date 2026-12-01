// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sift } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";

const RESOURCE_NAME = "Sift environment";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = sift.environment.RetrieveSingleParams;

/** The Sift environment with the key, with its status. */
export const { useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  sift.environment.Environment
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.sift.environments.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.sift.environments.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.sift.environments.watch(query).getCached(),
});

export interface RenameParams extends Pick<
  sift.environment.Environment,
  "key" | "name"
> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.sift.environments.dispatch(
      key,
      sift.environment.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

export type DeleteParams = sift.environment.Key | sift.environment.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.sift.environments.delete(data);
    return data;
  },
});
