// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { retention } from "@synnaxlabs/client";

import { Flux } from "@/flux";
import { flux } from "@/flux/aether";

/** The retention rules that match the query. A change to a rule updates the answer. */
export const { useResult: useResultList } = Flux.createRetrieve<
  retention.RetrieveMultipleParams,
  retention.Rule[]
>({
  name: "retention rules",
  ...flux.listReads(({ client, query }) => client.retentionRules.watch(query)),
});
