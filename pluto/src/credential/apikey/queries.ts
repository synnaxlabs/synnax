// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { auth, CrudeTimeStamp, resource } from "@synnaxlabs/client";
import { verbs } from "@synnaxlabs/x";

import { Flux } from "@/flux";

export type RetrieveQuery = {
  subject: resource.ID;
};

export const { useResult, useInvalidate, useRefresh } = Flux.createRetrieve<
  RetrieveQuery,
  auth.apiKey.APIKey[]
>({
  name: "API keys",
  retrieve: async ({ client, query: { subject } }) =>
    await client.auth.apiKeys.retrieve([subject]),
});

export type LifetimeQuery = {
  /**
   * When the reader asks, in nanoseconds since the epoch. The limit and the clock skew
   * change while a Console runs, so each new time reads them again.
   */
  at: number;
};

/** The Core's limit on the lifetime of a new API key, or null when it sets none. */
export const { useResult: useLifetime } = Flux.createRetrieve<
  LifetimeQuery,
  auth.apiKey.Lifetime | null
>({
  name: "API key lifetime",
  retrieve: async ({ client }) => await client.auth.retrieveAPIKeyLifetime(),
});

export interface CreateParams {
  subject: resource.ID;
  name: string;
  /** When the key stops logging in. Defaults to TimeStamp.MAX, which never expires. */
  expires?: CrudeTimeStamp;
}

export interface CreateResult {
  /** The only copy of the key's secret. */
  token: string;
  key: auth.apiKey.APIKey;
}

export const { useUpdate: useCreate } = Flux.createUpdate<CreateParams, CreateResult>({
  name: "API key",
  verbs: verbs.CREATE,
  update: async ({ client, data }) => await client.auth.apiKeys.create(data),
});

export const { useUpdate: useDelete } = Flux.createUpdate<auth.apiKey.Key>({
  name: "API key",
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.auth.apiKeys.delete(data);
    return data;
  },
});
