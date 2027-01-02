// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { query, Synnax } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { type destructor, type record, verbs } from "@synnaxlabs/x";

const BASE_QUERY = { includeStatus: true } as const;

/** Queries one record by key, with or without its status. */
export type KeyQuery = { key: string; includeStatus?: boolean };

interface Window<R> {
  records: R[];
}

interface WatchedList<R> {
  retrieve: () => Promise<Window<R>>;
  getCached: () => Window<R> | undefined;
  onChange: (handler: (window?: Window<R>) => void) => destructor.Destructor;
}

/** The calls of a client of records that own a status, which the queries make. */
export interface StatusedTable<R extends query.Data, M, A> {
  retrieve: (query: KeyQuery) => Promise<R>;
  watch: {
    (query: KeyQuery): query.Live<R>;
    (query: M): WatchedList<R>;
  };
  dispatch: (key: string, actions: A) => Promise<void>;
  delete: (keys: string | string[]) => Promise<void>;
}

export interface CreateQueriesArgs<R extends query.Data, M, A> {
  /** What one record is called in errors, such as "TCP server". */
  name: string;
  /** What several records are called in errors, such as "TCP servers". */
  pluralName: string;
  /** The client of the records. */
  table: (client: Synnax) => StatusedTable<R, M, A>;
  /** Builds the action that sets a path of a record. */
  set: (payload: { path: string[]; value: unknown }) => A;
}

/**
 * Creates the hooks that retrieve, list, rename, and delete records that own a status.
 * Each retrieve includes the status.
 */
export const createQueries = <
  R extends query.Data,
  M extends { readonly [key: string]: query.Params },
  A,
>({
  name,
  pluralName,
  table,
  set,
}: CreateQueriesArgs<R, M, A>) => {
  const { use, useResult: useRetrieve } = Flux.createRetrieve<KeyQuery, R>({
    name,
    normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
    retrieve: async ({ client, query }) => await table(client).retrieve(query),
    onChange: ({ client, query }, handler) =>
      table(client).watch(query).onChange(handler),
    getCached: ({ client, query }) => table(client).watch(query).getCached(),
  });
  const { use: useMultiple, useResult: useRetrieveMultiple } = Flux.createRetrieve<
    M,
    R[]
  >({
    name: pluralName,
    normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
    retrieve: async ({ client, query }) =>
      (await table(client).watch(query).retrieve()).records,
    onChange: ({ client, query }, handler) =>
      table(client)
        .watch(query)
        .onChange((w) => handler(w?.records)),
    getCached: ({ client, query }) => table(client).watch(query).getCached()?.records,
  });
  const { useUpdate: useRename } = Flux.createUpdate<record.KeyedNamed<string>>({
    name,
    verbs: verbs.RENAME,
    update: async ({ client, data }) => {
      const { key, name } = data;
      await table(client).dispatch(key, set({ path: ["name"], value: name }));
      return data;
    },
  });
  const { useUpdate: useDelete } = Flux.createUpdate<string | string[]>({
    name,
    verbs: verbs.DELETE,
    update: async ({ client, data }) => {
      await table(client).delete(data);
      return data;
    },
  });
  return { use, useRetrieve, useMultiple, useRetrieveMultiple, useRename, useDelete };
};
