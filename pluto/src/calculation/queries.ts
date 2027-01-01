// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { calculation } from "@synnaxlabs/client";

import { Flux } from "@/flux";
import { flux } from "@/flux/aether";

const RESOURCE_NAME = "calculation";
const PLURAL_RESOURCE_NAME = "calculations";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = calculation.RetrieveSingleParams;

/** The calculation with the key, with its status. */
export const { useResult, createResultSelector } = Flux.createRetrieve<
  RetrieveQuery,
  calculation.Calculation
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.calculations.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.calculations.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.calculations.watch(query).getCached(),
});

/**
 * The status of the calculation with the key. Compared by variant, message, and
 * description: a heartbeat that changes none of them is silenced.
 */
export const useResultStatus = createResultSelector(
  ({ status }) => status,
  (a, b) =>
    a?.variant === b?.variant &&
    a?.message === b?.message &&
    a?.description === b?.description,
);

export type ListQuery = calculation.RetrieveRequest;

/** The calculations that the query matches, with their statuses. */
export const { useResult: useResultMultiple } = Flux.createRetrieve<
  ListQuery,
  calculation.Calculation[]
>({
  name: PLURAL_RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  ...flux.listReads(({ client, query }) => client.calculations.watch(query)),
});
