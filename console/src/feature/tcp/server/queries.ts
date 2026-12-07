// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { tcp } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";

const RESOURCE_NAME = "TCP server";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = tcp.server.RetrieveSingleParams;

/** The TCP server with the key, with its status, from the typed server table. */
export const { useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  tcp.server.Server
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.tcp.servers.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.tcp.servers.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.tcp.servers.watch(query).getCached(),
});

export type DeleteParams = tcp.server.Key | tcp.server.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.tcp.servers.delete(data);
    return data;
  },
});
