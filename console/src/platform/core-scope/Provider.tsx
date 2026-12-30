// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import { Panel } from "@synnaxlabs/pluto";
import type { FC, PropsWithChildren, ReactElement } from "react";

export interface ScopeProps extends PropsWithChildren {
  /** The cluster key of the Core that the children work on. */
  core: string;
}

/** Points the client, the telemetry, and the control of its children at a Core. */
export interface Scope extends FC<ScopeProps> {}

const [ScopeContext, useScope] = context.create<Scope | null>({
  defaultValue: null,
  displayName: "CoreScope.ScopeContext",
});

// The composition root provides the scope, so nothing here knows how a Core is reached.
export { ScopeContext };

const [KeyContext, useKeyContext] = context.create<string | null>({
  defaultValue: null,
  displayName: "CoreScope.KeyContext",
});

/**
 * Returns the cluster key of the Core that the caller works on, or null for the Core of
 * the window. What a person opens from here lives on that Core.
 */
export const useKey = (): string | null => useKeyContext();

export interface ProviderProps extends PropsWithChildren {
  /** The cluster key of the Core, or null for the Core of the window. */
  core: string | null;
}

/** Points its children at a Core. Null leaves them on the Core of the window. */
export const Provider = ({ core, children }: ProviderProps): ReactElement => {
  const Scope = useScope();
  if (core == null || Scope == null) return <>{children}</>;
  return (
    <Scope core={core}>
      <KeyContext value={core}>{children}</KeyContext>
    </Scope>
  );
};

/** Points its children at the Core that has the resource of the current tab. */
export const Tab = ({ children }: PropsWithChildren): ReactElement => (
  <Provider core={Panel.useTabCore()}>{children}</Provider>
);
