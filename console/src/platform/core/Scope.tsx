// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax as Client } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Synnax } from "@synnaxlabs/pluto";
import type { PropsWithChildren, ReactElement } from "react";

/** A Core other than the one that the Console is connected to. */
export interface Scope {
  client: Client;
  /** The name that people know the Core by here. */
  name: string;
}

const [Context, useContext] = context.create<Scope | null>({
  defaultValue: null,
  displayName: "Core.Scope",
});

/** Returns the other Core that the page around it is about, or null for this Core. */
export const useScope = (): Scope | null => useContext();

export interface ScopeProviderProps extends PropsWithChildren {
  scope: Scope | null;
}

/**
 * Makes its children read from and act on another Core. A modal draws outside the page
 * that opens it, so pass the scope in its params and wrap its content in this again.
 */
export const ScopeProvider = ({
  scope,
  children,
}: ScopeProviderProps): ReactElement => {
  if (scope == null) return <>{children}</>;
  return (
    <Context value={scope}>
      <Synnax.ClientProvider client={scope.client}>{children}</Synnax.ClientProvider>
    </Context>
  );
};
