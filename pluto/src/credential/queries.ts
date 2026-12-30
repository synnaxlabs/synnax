// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { auth } from "@synnaxlabs/client";

import { Flux } from "@/flux";

/**
 * Gives a user a new password, deletes their other credentials, and ends their
 * sessions.
 */
export const { useUpdate: useReset } = Flux.createUpdate<auth.ResetCredentialsParams>({
  name: "credentials",
  verbs: { present: "reset", past: "reset", participle: "resetting" },
  update: async ({ client, data }) => {
    await client.auth.resetCredentials(data);
    return data;
  },
});
