// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { replication, resource } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";

/** Every policy that the Core keeps, kept live. */
export const { useResult: useResultPolicies } = Flux.createRetrieve<
  replication.policy.RetrieveMultipleParams,
  replication.policy.Policy[]
>({
  name: "policies",
  retrieve: async ({ client, query }) =>
    (await client.replication.policies.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.replication.policies.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) =>
    client.replication.policies.watch(query).getCached()?.records,
});

/** The names of the given resources, kept live. Leaves out each one that is deleted. */
export const { useResult: useResultNames } = Flux.createRetrieve<
  { ids: resource.ID[] },
  resource.Resource[]
>({
  name: "names",
  retrieve: async ({ client, query: { ids } }) => await client.resources.retrieve(ids),
  onChange: ({ client, query: { ids } }, handler) =>
    client.resources.watch(ids).onChange(handler),
  getCached: ({ client, query: { ids } }) => client.resources.watch(ids).getCached(),
});
