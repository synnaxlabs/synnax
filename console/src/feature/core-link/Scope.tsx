// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Control, Flux, Staleness, Synnax, Telem } from "@synnaxlabs/pluto";
import { array } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import type { CoreScope } from "@/platform/core-scope";

const LINKS = { includeStatus: true } as const;

const { useResult } = Flux.createRetrieve<typeof LINKS, link.Link[]>({
  name: "links",
  retrieve: async ({ client, query }) =>
    (await client.links.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.links.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) => client.links.watch(query).getCached()?.records,
  equal: array.equal,
  useClient: Synnax.useWindow,
});

/** Points its children at a linked Core, by the cluster key of that Core. */
export const Scope: CoreScope.Scope = ({ core, children }): ReactElement | null => {
  const { data: links } = useResult(LINKS);
  if (links == null) return null;
  const link = links.find(({ status }) => status?.details.cluster === core);
  if (link == null)
    return <Status.Summary variant="disabled" message="No link to this Core" />;
  return (
    <Synnax.LinkedProvider link={link.key}>
      <Telem.Provider>
        <Staleness.Provider>
          <Control.Colors>{children}</Control.Colors>
        </Staleness.Provider>
      </Telem.Provider>
    </Synnax.LinkedProvider>
  );
};
Scope.displayName = "CoreLink.Scope";
