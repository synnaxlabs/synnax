// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { auth, resource } from "@synnaxlabs/client";

import { Flux } from "@/flux";

export type RetrieveQuery = {
  subject: resource.ID;
};

export const { useResult, useInvalidate, useRefresh } = Flux.createRetrieve<
  RetrieveQuery,
  auth.Session[]
>({
  name: "sessions",
  retrieve: async ({ client, query: { subject } }) =>
    await client.auth.sessions.retrieve([subject]),
});

/** Logs out sessions. A client with an API key logs in again by itself. */
export const { useUpdate: useDelete } = Flux.createUpdate<auth.SessionKey[]>({
  name: "sessions",
  verbs: { present: "log out", past: "logged out", participle: "logging out" },
  update: async ({ client, data }) => {
    await client.auth.sessions.delete(...data);
    return data;
  },
});
