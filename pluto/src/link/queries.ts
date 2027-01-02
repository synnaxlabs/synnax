// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link } from "@synnaxlabs/client";
import { type record, verbs } from "@synnaxlabs/x";

import { Flux } from "@/flux";
import { flux } from "@/flux/aether";

const RESOURCE_NAME = "link";
const PLURAL_RESOURCE_NAME = "links";

const BASE_QUERY = { includeStatus: true } as const;

export type ListQuery = link.RetrieveRequest;

/**
 * Lists the links to other Cores by name with their statuses, unless the query sets an
 * order.
 */
export const useList = ({
  query,
  ...rest
}: Omit<
  Flux.UseListParams<ListQuery, link.Link>,
  "itemQuery" | "name"
> = {}): Flux.UseListReturn<link.Key, link.Link> =>
  Flux.useList<ListQuery, link.Link, link.RetrieveSingleParams>(
    (client) => client.links,
    {
      ...rest,
      name: PLURAL_RESOURCE_NAME,
      query:
        query === null
          ? null
          : { ...BASE_QUERY, order: { field: "name", descending: false }, ...query },
      itemQuery: (key) => ({ ...BASE_QUERY, key }),
    },
  );

/** Every link that the query matches with its status, kept live. */
export const { useResult: useResultList } = Flux.createRetrieve<ListQuery, link.Link[]>(
  {
    name: PLURAL_RESOURCE_NAME,
    ...flux.listReads(({ client, query }) =>
      client.links.watch({ ...BASE_QUERY, ...query }),
    ),
  },
);

/** Reads a link with its status, and follows both. */
export const { useResult } = Flux.createRetrieve<link.RetrieveSingleParams, link.Link>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.links.retrieve(query),
  onChange: ({ client, query }, handler) => client.links.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.links.watch(query).getCached(),
});

export const { useUpdate: useRename } = Flux.createUpdate<record.KeyedNamed<link.Key>>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.links.dispatch(key, link.set({ path: ["name"], value: name }));
    return data;
  },
});
