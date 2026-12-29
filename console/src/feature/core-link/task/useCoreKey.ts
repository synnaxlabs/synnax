// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link, Synnax } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";

/** The cluster key of the Core that a link leads to. */
const { useResult } = Flux.createRetrieve<{ link: link.Key }, string>({
  name: "Core",
  retrieve: async ({ client, query }) => {
    const there: Synnax = await client.links.open(query.link);
    try {
      return (await there.connect()).details.clusterKey;
    } finally {
      await there.close();
    }
  },
});

/**
 * @returns the cluster key of the Core that the link leads to, or undefined until that
 * Core answers.
 */
export const useCoreKey = (link: link.Key): string | undefined =>
  useResult({ link }).data;
