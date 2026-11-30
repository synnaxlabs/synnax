// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { kafka } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";

const RESOURCE_NAME = "Kafka cluster";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = kafka.cluster.RetrieveSingleParams;

/** The Kafka cluster with the key, with its status. */
export const { useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  kafka.cluster.Cluster
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.kafka.clusters.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.kafka.clusters.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.kafka.clusters.watch(query).getCached(),
});

export interface RenameParams extends Pick<kafka.cluster.Cluster, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.kafka.clusters.dispatch(
      key,
      kafka.cluster.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

export type DeleteParams = kafka.cluster.Key | kafka.cluster.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.kafka.clusters.delete(data);
    return data;
  },
});
