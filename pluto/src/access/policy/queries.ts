// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { access } from "@synnaxlabs/client";

import { Flux } from "@/flux";

const RESOURCE_NAME = "policy";

export type RetrieveQuery = {
  key: access.policy.Key;
};

export const { use } = Flux.createRetrieve<RetrieveQuery, access.policy.Policy>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.access.policies.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.access.policies.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.access.policies.watch(query).getCached(),
});
