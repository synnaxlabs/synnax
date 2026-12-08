// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { udp } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { type record, verbs } from "@synnaxlabs/x";

const RESOURCE_NAME = "UDP socket";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = udp.socket.RetrieveSingleParams;

/** The UDP socket with the key, with its status. */
export const { useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  udp.socket.Socket
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.udp.sockets.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.udp.sockets.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.udp.sockets.watch(query).getCached(),
});

export type DeleteParams = udp.socket.Key | udp.socket.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.udp.sockets.delete(data);
    return data;
  },
});

export const { useUpdate: useRename } = Flux.createUpdate<
  record.KeyedNamed<udp.socket.Key>
>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.udp.sockets.dispatch(
      key,
      udp.socket.set({ path: ["name"], value: name }),
    );
    return data;
  },
});
